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

// The fixed commands a host executes change only by deliberate review. These
// hashes pin the exact scripts both without and with the fixture-agent build
// tag (fixture composition is detected from the registrations rather than
// from a test-only build API).
func TestComposedScriptsMatchThePinnedHashes(t *testing.T) {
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
		"collect":   "8e2156daebfb9e0121a35006bb9aba89b57ba1e0dda24c58e940cb2ccba4904e",
		"attention": "030e0e5d637321afab2df78165179bbfaaf2738515a24eac75bafb0b0ff5ce07",
		"probe":     "e9ff1971591d8e687eb439d71f1a5c756aac186804f04aaa474c555ccdf8ae8f",
	}
	if fixture {
		want = map[string]string{
			"collect":   "16fd97633783ed2f1f807b1850d3f7dce21c6bb441adf58c7af20f9905217ef5",
			"attention": "57487a850cb46e2d98734cae6dfbf3c5852c8b40995fa3e136404b9e6158e880",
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
			t.Errorf("%s script hash %s, want the pinned %s (length %d)", name, hash, want[name], len(script))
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
