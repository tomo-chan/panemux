package hostlink

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/agent"
	"panemux/internal/ports"
)

func TestComposeCollectRejectsAnInvalidRegistration(t *testing.T) {
	ok := testCollectionDriver{
		hints:    []string{"third"},
		sections: []ports.CollectSection{{Name: "state", Stage: ports.StageLive}},
	}
	registration := func(id string, collection ports.CollectionDriver) ports.AgentRegistration {
		return ports.AgentRegistration{ID: id, DisplayName: id, Collection: collection}
	}
	tests := []struct {
		name          string
		want          string
		registrations []ports.AgentRegistration
	}{
		{"valid", "", []ports.AgentRegistration{registration("third", ok)}},
		{"a board-only registration", "", []ports.AgentRegistration{{ID: "fourth", DisplayName: "fourth"}}},
		{"a slash-led process path hint", "", []ports.AgentRegistration{
			registration("third", testCollectionDriver{sections: ok.sections, hints: []string{"/x-y/z.js"}}),
		}},
		{"an invalid agent ID", `"bad id" has an invalid ID`, []ports.AgentRegistration{registration("bad id", ok)}},
		{"two registrations for one agent", `"third" is registered twice`, []ports.AgentRegistration{
			registration("third", ok), registration("third", ok),
		}},
		{"a duplicate section", `section "third/state" is declared twice`, []ports.AgentRegistration{
			registration("third", ok.withSections(
				ports.CollectSection{Name: "state"}, ports.CollectSection{Name: "state", Stage: ports.StageStopped})),
		}},
		{"an unknown collect stage", `invalid collect stage 99`, []ports.AgentRegistration{
			registration("third", ok.withSections(ports.CollectSection{Name: "state", Stage: ports.CollectStage(99)})),
		}},
		{"a section name with a slash", `invalid section name "a/b"`, []ports.AgentRegistration{
			registration("third", ok.withSections(ports.CollectSection{Name: "a/b"})),
		}},
		{"an empty section name", `invalid section name ""`, []ports.AgentRegistration{
			registration("third", ok.withSections(ports.CollectSection{Name: ""})),
		}},
		{"a process hint the prefilter cannot carry", `invalid process hint "a|b"`, []ports.AgentRegistration{
			registration("third", testCollectionDriver{sections: ok.sections, hints: []string{"a|b"}}),
		}},
		{"a process path hint with a space", `invalid process hint "/x y"`, []ports.AgentRegistration{
			registration("third", testCollectionDriver{sections: ok.sections, hints: []string{"/x y"}}),
		}},
		{"a process path hint with a quote", `invalid process hint "/x'y"`, []ports.AgentRegistration{
			registration("third", testCollectionDriver{sections: ok.sections, hints: []string{"/x'y"}}),
		}},
		{"no process hint", `"third" has no process hint`, []ports.AgentRegistration{
			registration("third", testCollectionDriver{sections: ok.sections}),
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := composeCollect(tc.registrations)
			if tc.want == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

// A composed plan puts each adapter's live sections before the common ones
// and its stopped sections after them, and only the full run has the latter.
func TestComposeCollectOrdersSectionsByStage(t *testing.T) {
	adapter := testCollectionDriver{
		hints: []string{"third"},
		sections: []ports.CollectSection{
			{Name: "logs", Stage: ports.StageStopped, Script: "echo logs\n"},
			{Name: "state", Stage: ports.StageLive, Files: true, Script: "echo state\n"},
		},
	}
	plans := composeTestPlans(t, testRegistration("third", adapter))

	assert.Equal(t,
		[]string{"third/state", "ps", "exe", "tmux", sectionCWD, "argv", "env", "third/logs"},
		plans.full.sections)
	assert.Equal(t,
		[]string{"third/state", "ps", "exe", "tmux", sectionCWD, "argv", "env"},
		plans.live.sections)
	assert.Less(t, strings.Index(plans.full.script, "echo state"), strings.Index(plans.full.script, "::section ps"))
	assert.Greater(t, strings.Index(plans.full.script, "echo logs"), strings.Index(plans.full.script, "::section env"))
	assert.NotContains(t, plans.live.script, "echo logs")
	assert.True(t, strings.HasSuffix(plans.full.script, collectEnd))
	assert.True(t, strings.HasSuffix(plans.live.script, collectEnd))
	assert.Contains(t, plans.full.script, "-v ci='third'")
}

// Composition owns the boundary between two fragments: a section script
// that is valid shell without a final newline must not consume the next
// section's header.
func TestComposeCollectTerminatesAScriptFragmentWithoutANewline(t *testing.T) {
	adapter := testCollectionDriver{
		hints:    []string{"third"},
		sections: []ports.CollectSection{{Name: "state", Stage: ports.StageLive, Script: "printf x"}},
	}
	plans := composeTestPlans(t, testRegistration("third", adapter))

	assert.Contains(t, plans.live.script, "printf x\necho '::section ps'")
	assert.NotContains(t, plans.live.script, "printf xecho '::section ps'")
}

func TestComposePrefilterHintsSeparatesComponentsAndCommandPaths(t *testing.T) {
	registrations := []ports.AgentRegistration{
		{
			ID:         "sensitive",
			Collection: testCollectionDriver{hints: []string{"exact", "/Pkg/Cli.js"}},
			Task:       &ports.TaskProcessRule{CaseSensitiveNames: true},
		},
		{
			ID:         "insensitive",
			Collection: testCollectionDriver{hints: []string{"legacy", "/Mixed/Cli.js"}},
			Task:       &ports.TaskProcessRule{},
		},
	}

	plans := composeTestPlans(t, registrations...)
	assert.Equal(t, "exact", plans.prefilterCaseSensitive)
	assert.Equal(t, "legacy", plans.prefilterCaseInsensitive)
	// awk's -v assignment consumes one layer of backslashes before the value
	// becomes the regular expression. The script therefore carries two, as the
	// pre-move composition did byte-for-byte.
	assert.Equal(t, `/Pkg/Cli\\.js`, plans.prefilterSubstringCaseSensitive)
	assert.Equal(t, `/mixed/cli\\.js`, plans.prefilterSubstringCaseInsensitive)
	assert.Equal(t, "exact|/Pkg/Cli.js|legacy|/Mixed/Cli.js", plans.prefilter)
}

func TestComposePrefilterHintsIncludesBoardPatterns(t *testing.T) {
	registrations := []ports.AgentRegistration{
		{
			ID:    "boarded",
			Board: &ports.BoardProcessRule{Patterns: []string{"boarded-*", "other"}},
			Task:  &ports.TaskProcessRule{},
		},
	}
	plans := composeTestPlans(t, registrations...)
	assert.Equal(t, "boarded|other", plans.prefilterCaseInsensitive)
}

// The attention script is the full script without its stopped-session
// sections: the live part is shared, not copied.
func TestAttentionScript_IsTheLivePartOfTheCollection(t *testing.T) {
	registrations := agent.Registrations()
	plans := mustComposeCollect(registrations)
	for _, registration := range registrations {
		if registration.Collection == nil {
			continue
		}
		for _, section := range registration.Collection.Sections() {
			if section.Stage != ports.StageStopped {
				continue
			}
			name := registration.ID + "/" + section.Name
			assert.Contains(t, plans.full.script, "::section "+name, name)
			assert.NotContains(t, plans.live.script, "::section "+name, name)
		}
	}
	assert.True(t, strings.HasPrefix(plans.full.script, strings.TrimSuffix(plans.live.script, collectEnd)))
}
