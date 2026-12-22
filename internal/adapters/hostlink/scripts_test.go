package hostlink

import (
	"crypto/sha256"
	"fmt"
	"testing"

	"panemux/internal/agent"
)

// The stage-5 move must not change the fixed commands a host executes.
// These hashes pin the exact scripts composed from main before the move,
// both without and with the fixture-agent build tag (fixture composition is
// detected from the registrations rather than from a test-only build API).
func TestComposedScriptsMatchThePreMoveHashes(t *testing.T) {
	plans := mustComposeCollect(agent.Registrations())
	probe := mustComposeProbe(probeAgentIDs(agent.Registrations()))
	fixture := false
	for _, registration := range agent.Registrations() {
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
