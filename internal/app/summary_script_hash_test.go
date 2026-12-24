package app

import (
	"crypto/sha256"
	"fmt"
	"testing"

	"panemux/internal/agent"
	"panemux/internal/ports"
)

// The fixed scripts a host executes to read a conversation for a summary do
// not change silently. Claude, Codex and Devin pin the scripts composed before
// the stage-5 move; agy pins its initial script. Every value a script carries
// is fixed here.
func TestSummaryLogScriptsMatchTheirPinnedHashes(t *testing.T) {
	sessionIDs := map[string]string{
		"agy":                   "11111111-1111-4111-8111-111111111111",
		"claude":                "s10",
		"codex":                 "019a1f2e-7c21-7e0a-8b3d-55f0c2b8e41a",
		"devin":                 "persistent-boursin",
		"panemux-fixture-agent": "11111111-2222-4333-8444-555555555501",
	}
	want := map[string]string{
		"agy":    "6a052a5068c4bbfd477c0ce6f8dd7af5aa64c999e1466196fa0aad0fb6d9a606",
		"claude": "e4fb8c87c2be20342e64587430820f6b5334c0f82ab105414c0f12a1cf36bb7f",
		"codex":  "eb2c935956cb3726f2cdc95a735966d80790d9708daae21b874ad8364a6b7668",
		"devin":  "79420bcf5e90abde91b44cb555a97925ea809e58a54f308b0741297d828caf28",
	}
	log := ports.LogVersion{ModTime: 1790000000, Size: 12345}
	seen := 0
	for _, registration := range agent.Registrations() {
		if registration.SummarySource == nil {
			continue
		}
		if registration.ID == "panemux-fixture-agent" {
			want[registration.ID] = "5feb132358ec945f20736a1761716d40e992f1216be7e36f7486e7d0e6bee8a0"
		}
		script, err := registration.SummarySource.LogScript(sessionIDs[registration.ID], log)
		if err != nil {
			t.Errorf("%s: %v", registration.ID, err)
			continue
		}
		if hash := fmt.Sprintf("%x", sha256.Sum256([]byte(script))); hash != want[registration.ID] {
			t.Errorf(
				"%s script hash %s, want the pre-move %s (length %d)",
				registration.ID, hash, want[registration.ID], len(script),
			)
		}
		seen++
	}
	if seen != len(want) {
		t.Errorf("hashed %d summary scripts, want %d registered sources", seen, len(want))
	}
}
