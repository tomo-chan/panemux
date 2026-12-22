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
	"panemux/internal/session"
	"panemux/internal/tasks"
)

// The stage-5 move must not change the fixed commands a host executes.
// These hashes pin exact launch scripts composed from main before the move,
// both without and with the fixture-agent build tag. The inputs are fixed;
// every variable the script carries is therefore part of the pinned bytes.
func TestLaunchScriptsMatchThePreMoveHashes(t *testing.T) {
	composer, err := app.ComposeLaunch(agent.DriverRegistrations(), session.ValidateRemotePath)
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
	for name, input := range params {
		script, err := composer.BuildScript(input)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if hash := fmt.Sprintf("%x", sha256.Sum256([]byte(script))); hash != want[name] {
			t.Errorf("%s script hash %s, want the pre-move %s (length %d)", name, hash, want[name], len(script))
		}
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
	svc := composedTaskService(tasks.Options{}, nil, func(context.Context, string) ([]byte, error) {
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
}
