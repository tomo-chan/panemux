package api

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"

	"panemux/internal/agent"
	"panemux/internal/app"
	"panemux/internal/ports"
	"panemux/internal/session"
)

// The stage-5 move must not change the fixed commands the pre-existing
// agents execute. agy's launch registration adds its own case blocks to the
// composed scripts, so the pre-move baseline is composed without agy; agy's
// production cases are pinned separately below. The inputs are fixed; every
// variable the script carries is therefore part of the pinned bytes.
func TestLaunchScriptsMatchThePreMoveHashes(t *testing.T) {
	composer, err := app.ComposeLaunch(
		launchRegistrationsWithoutAgy(agent.DriverRegistrations()), session.ValidateRemotePath)
	if err != nil {
		t.Fatal(err)
	}
	tag := strings.Repeat("a", 32)
	params := launchHashInputs(tag)
	want := ordinaryLaunchHashes()
	if hasFixtureLaunchDriver() {
		want = fixtureLaunchHashes()
		params["panemux-fixture-agent:new"] = app.LaunchParams{
			Agent: "panemux-fixture-agent", Mode: app.LaunchNew,
			SessionID:   "11111111-2222-4333-8444-555555555501",
			TmuxSession: "task-11111111", CWD: "/workspace/user/project",
			Prompt: "fix the tests\ncontinue", Tag: tag,
		}
	}
	assertLaunchScriptHashes(t, composer, params, want, "pre-move")
}

// The agy cases added to the production composition are byte-pinned in both
// ordinary and fixture-agent builds. The fixture agent's case changes the
// composed bytes even when the input is agy's, hence the separate hashes.
func TestAgyLaunchScriptsMatchThePinnedHashes(t *testing.T) {
	composer, err := app.ComposeLaunch(agent.DriverRegistrations(), session.ValidateRemotePath)
	if err != nil {
		t.Fatal(err)
	}
	params := agyLaunchHashInputs(strings.Repeat("a", 32))
	want := ordinaryAgyLaunchHashes()
	if hasFixtureLaunchDriver() {
		want = fixtureAgyLaunchHashes()
	}
	assertLaunchScriptHashes(t, composer, params, want, "pinned")
}

func assertLaunchScriptHashes(
	t *testing.T, composer *app.LaunchComposer, params map[string]app.LaunchParams, want map[string]string, kind string,
) {
	t.Helper()
	for name, input := range params {
		script, err := composer.BuildScript(input)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if hash := fmt.Sprintf("%x", sha256.Sum256([]byte(script))); hash != want[name] {
			t.Errorf("%s script hash %s, want the %s %s (length %d)", name, hash, kind, want[name], len(script))
		}
	}
}

func launchRegistrationsWithoutAgy(registrations []ports.AgentRegistration) []ports.AgentRegistration {
	out := make([]ports.AgentRegistration, 0, len(registrations))
	for _, registration := range registrations {
		if registration.ID != "agy" {
			out = append(out, registration)
		}
	}
	return out
}

func agyLaunchHashInputs(tag string) map[string]app.LaunchParams {
	cwd := "/workspace/user/project"
	prompt := "fix the tests\ncontinue"
	return map[string]app.LaunchParams{
		"agy:new": {
			Agent: "agy", Mode: app.LaunchNew, TmuxSession: "task-89abcdef",
			CWD: cwd, Prompt: prompt, Tag: tag,
		},
		"agy:resume": {
			Agent: "agy", Mode: app.LaunchResume, SessionID: "01a0e2b9-d054-4cc2-9278-a5e25ebcc524",
			TmuxSession: "task-01a0e2b9", CWD: cwd, Tag: tag,
		},
	}
}

func launchHashInputs(tag string) map[string]app.LaunchParams {
	cwd := "/workspace/user/project"
	prompt := "fix the tests\ncontinue"
	return map[string]app.LaunchParams{
		"claude:new": {
			Agent: "claude", Mode: app.LaunchNew, SessionID: "0a1b2c3d-e4f5-4678-89ab-cdef01234567",
			TmuxSession: "task-0a1b2c3d", CWD: cwd, Prompt: prompt, Tag: tag,
		},
		"claude:resume": {
			Agent: "claude", Mode: app.LaunchResume, SessionID: "0a1b2c3d-e4f5-4678-89ab-cdef01234567",
			TmuxSession: "task-0a1b2c3d", CWD: cwd, Tag: tag, ReuseSession: true,
		},
		"codex:new": {
			Agent: "codex", Mode: app.LaunchNew, TmuxSession: "task-0a1b2c3d",
			CWD: cwd, Prompt: prompt, Tag: tag,
		},
		"codex:resume": {
			Agent: "codex", Mode: app.LaunchResume, SessionID: "019a1f2e-7c21-7e0a-8b3d-55f0c2b8e41a",
			TmuxSession: "task-c2b8e41a", CWD: cwd, Tag: tag,
		},
		"devin:new": {
			Agent: "devin", Mode: app.LaunchNew, TmuxSession: "task-0f0e0d0c",
			CWD: cwd, Prompt: prompt, Tag: tag,
		},
		"devin:resume": {
			Agent: "devin", Mode: app.LaunchResume, SessionID: "persistent-boursin",
			TmuxSession: "task-c810dc23", CWD: cwd, Tag: tag, ReuseSession: true,
		},
	}
}

func ordinaryAgyLaunchHashes() map[string]string {
	return map[string]string{
		"agy:new":    "e15e5fdfcea224f316c155243a16da5935494d2d3211e0b628b6b32e2a88ad1c",
		"agy:resume": "8bba34d9dd56aec8f37e1eff75abcd4ef57aa82c20b41dfdb22ba81647716fd3",
	}
}

func fixtureAgyLaunchHashes() map[string]string {
	return map[string]string{
		"agy:new":    "965e91943ebc47d81b82d2c67c1876d60b5c384a1ca6138d411217e5d19f1c6e",
		"agy:resume": "57c177d4a2764f1dec3dbe1375a417abd154d33480be1b35bbe48d9e246b768a",
	}
}

func ordinaryLaunchHashes() map[string]string {
	return map[string]string{
		"claude:new":    "ceaf5dec8acda0761debb16c721fe4383ac0c647bf9f588dee48a32f40f78fc5",
		"claude:resume": "b66229a385d2b0baa1ffa1ee2d595ddc9782e6a91840ffdc270c85e7d5868153",
		"codex:new":     "8c81e877de7b0d1c6e3bef74bd5c553c63a4cba4209dd6534cf4df909addecdd",
		"codex:resume":  "a91205f9c6aa352d7368d556bf500d49fa03e08c3d357cfd4a695758ed34bb2a",
		"devin:new":     "c38ef3548a0f29d121a38e1eb3f2ea05e6816a548dd75c58d3aaf9076d480c61",
		"devin:resume":  "4e45b8dd7aa33fb85d9bca377d13a71871b6b213c712143ca721f2cfc41be52f",
	}
}

func fixtureLaunchHashes() map[string]string {
	return map[string]string{
		"claude:new":                "7dd4cddede5a06a49aed286c2fa7040be7e8104ae7d90835c8d0c9bb6a1d94b2",
		"claude:resume":             "bf3b8458b247832ec222fd14f6f6b53f883ac8742ec4a64ed24e6b0821da5044",
		"codex:new":                 "78a7f5ffa4f877347fd4717e0d16b09590273eba3cabfdb50648d2468ed1a2eb",
		"codex:resume":              "d21e6577e2b91154d2bd07ef506e087d29a2b691ea8c4d5b374b128dd246c9be",
		"devin:new":                 "7c18a2e452fa0d335346a641ae3449287660f1b6392dbea92e52bcd28d487bf3",
		"devin:resume":              "66e48856ab0931aa8d389c77ef6c1fe2f3ef8a0262432a176ba4154492e6ea70",
		"panemux-fixture-agent:new": "85640551dcd0825dec9f6dd8d777740b1d4db0115645f7217e1a723f039e25ce",
	}
}

func hasFixtureLaunchDriver() bool {
	for _, registration := range agent.DriverRegistrations() {
		if registration.ID == "panemux-fixture-agent" {
			return true
		}
	}
	return false
}

func TestTaskLaunchLinkDelegatesToTheTaskService(t *testing.T) {
	reported := 0
	svc := composedTaskService(taskServiceTestOptions{
		AvailabilityObserved: func(string) { reported++ },
	}, nil, func(context.Context, string) ([]byte, error) {
		return nil, errors.New("collect failed")
	}, nil)
	t.Cleanup(svc.Close)
	link := &taskLaunchLink{service: svc}

	_, found, err := link.FindResumeTarget(context.Background(), "", "claude", "session", "task-session")
	if err == nil {
		t.Fatal("FindResumeTarget returned the collection success the service did not have")
	}
	if found {
		t.Fatal("FindResumeTarget found a task in a failed collection")
	}

	before := svc.ObservationRevision("")
	link.InvalidateObservation("")
	if got := svc.ObservationRevision(""); got != before+1 {
		t.Fatalf("InvalidateObservation revision %d, want %d", got, before+1)
	}

	reported = 0
	link.ResetProbe("")
	if reported != 1 {
		t.Fatalf("ResetProbe reports %d availability observations, want 1", reported)
	}
}
