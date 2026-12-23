package hostlink

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/agent"
	"panemux/internal/ports"
)

// The stage-5 move must not change the fixed commands a host executes.
// These hashes pin the exact scripts composed from main before the move,
// both without and with the fixture-agent build tag (fixture composition is
// detected from the registrations rather than from a test-only build API).
func TestComposedScriptsMatchThePreMoveHashes(t *testing.T) {
	registrations := registrationsWithoutAgy(agent.Registrations())
	plans := mustComposeCollect(registrations)
	probe := mustComposeProbe(probeAgentIDs(registrations))
	fixture := false
	for _, registration := range registrations {
		if registration.ID == "panemux-fixture-agent" {
			fixture = true
		}
	}
	want := map[string]string{
		"collect":   "6dfaf69ff24d51dcd41720bd1943c8050d76b6c1c9db2982a9847d561c65dc77",
		"attention": "6ff161b71c04d2d788f87e1e4428a69da28410e26c6a939b101c7e4b7ef2d7c1",
		"probe":     "e9ff1971591d8e687eb439d71f1a5c756aac186804f04aaa474c555ccdf8ae8f",
	}
	if fixture {
		want = map[string]string{
			"collect":   "da20590319b999afdf1fb9326ca985e24c252563be5131cfaa65692670cd71c0",
			"attention": "0dc487a3bf6a6f49408d98b2466c9ee748951ebaf844ffa746c1cf5d531ff1bb",
			"probe":     "eda48f918fb162e64f9be7c514e115bb5a5ddaed3d28daf38b738924e59ddfc4",
		}
	}
	got := map[string]string{
		"collect":   plans.full.script,
		"attention": plans.live.script,
		"probe":     probe,
	}
	for name, script := range got {
		if hash := fmt.Sprintf("%x", sha256.Sum256([]byte(script))); hash != want[name] {
			t.Errorf("%s script hash %s, want the pre-move %s (length %d)", name, hash, want[name], len(script))
		}
	}
}

func registrationsWithoutAgy(registrations []ports.AgentRegistration) []ports.AgentRegistration {
	out := make([]ports.AgentRegistration, 0, len(registrations))
	for _, registration := range registrations {
		if registration.ID != "agy" {
			out = append(out, registration)
		}
	}
	return out
}

// agy's registration widens the fixed prefilter so its processes receive the
// same cwd, argv and environment probes other Board agents receive. Collection
// moves its hint with the adapter to the front of that alternation, which does
// not change what the alternation matches, and adds only agy's own sections.
// Its launch and resume ports widen the fixed CLI probe in registration order;
// every other byte of the host scripts stays unchanged.
func TestAgyOnlyAddsItsCollectionSectionsAndMovesItsPrefilterHint(t *testing.T) {
	withAgy := mustComposeCollect(agent.Registrations())
	without := registrationsWithoutAgy(agent.Registrations())
	withoutAgy := mustComposeCollect(without)

	assert.Equal(t, "agy|"+withoutAgy.prefilterCaseSensitive, withAgy.prefilterCaseSensitive)
	assert.Equal(t, withoutAgy.prefilterCaseInsensitive, withAgy.prefilterCaseInsensitive)
	assert.Equal(t, withoutAgy.prefilterSubstringCaseSensitive, withAgy.prefilterSubstringCaseSensitive)
	assert.Equal(t, withoutAgy.prefilterSubstringCaseInsensitive, withAgy.prefilterSubstringCaseInsensitive)
	probeWithoutAgy := mustComposeProbe(probeAgentIDs(without))
	wantProbe := strings.Replace(probeWithoutAgy, "probe_cli claude\n", "probe_cli agy\nprobe_cli claude\n", 1)
	assert.Equal(t, wantProbe, mustComposeProbe(probeAgentIDs(agent.Registrations())))
	require.Contains(t, withAgy.full.script, "echo '::section agy/open'\n")
	require.Contains(t, withAgy.full.script, "echo '::section agy/conversations'\n")
	assertOnlyPrefilterDiffers(t, withoutAgy.full.script, withoutAgyCollectionSections(withAgy.full.script),
		withoutAgy.prefilterCaseSensitive, withAgy.prefilterCaseSensitive)
	assertOnlyPrefilterDiffers(t, withoutAgy.live.script, withoutAgyCollectionSections(withAgy.live.script),
		withoutAgy.prefilterCaseSensitive, withAgy.prefilterCaseSensitive)
}

// withoutAgyCollectionSections removes agy's two section blocks, which the
// registration order puts before claude's live and stopped sections.
func withoutAgyCollectionSections(script string) string {
	for _, pair := range [][2]string{
		{"echo '::section agy/open'\n", "echo '::section claude/state'\n"},
		{"echo '::section agy/conversations'\n", "echo '::section claude/transcripts'\n"},
	} {
		start := strings.Index(script, pair[0])
		end := strings.Index(script, pair[1])
		if start < 0 && end < 0 {
			continue
		}
		if start < 0 || end < 0 || end < start {
			panic("agy collection section not found in composed script")
		}
		script = script[:start] + script[end:]
	}
	return script
}

func assertOnlyPrefilterDiffers(t *testing.T, before, after, beforeHints, afterHints string) {
	t.Helper()
	beforeAssignment := "-v cs='" + beforeHints + "'"
	afterAssignment := "-v cs='" + afterHints + "'"
	require.Contains(t, before, beforeAssignment)
	want := strings.Replace(before, beforeAssignment, afterAssignment, 1)
	assert.Equal(t, want, after)
}
