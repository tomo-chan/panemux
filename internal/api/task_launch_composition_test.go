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
)

// These hashes pin the exact launch scripts a host executes, both without
// and with the fixture-agent build tag, so a change to the fixed commands is
// explicit in review. The inputs are fixed; every variable the script carries
// is therefore part of the pinned bytes.
func TestLaunchScriptsMatchThePinnedHashes(t *testing.T) {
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
			t.Errorf("%s script hash %s, want the pinned %s (length %d)", name, hash, want[name], len(script))
		}
	}
}

func launchHashInputs(tag string) map[string]app.LaunchParams {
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
		"agy:new":       "e15e5fdfcea224f316c155243a16da5935494d2d3211e0b628b6b32e2a88ad1c",
		"agy:resume":    "8bba34d9dd56aec8f37e1eff75abcd4ef57aa82c20b41dfdb22ba81647716fd3",
		"claude:new":    "2622f08c5c0ac56d53584bb59236b4d573935c76adb52402556f69d05061cfea",
		"claude:resume": "2899d5e97498b9cf6d62ca43467eeae6f56f417383e67ed0e363896d984fcb6c",
		"codex:new":     "29d23486432d3627714dd23aff2586a357d2f5e88b0fb6dcc3b531ba680b4494",
		"codex:resume":  "821e25793f6698bf75d19f915a515b5a8745003e9286f8ae4f1a973e1efd77c6",
		"devin:new":     "d9407530587b0301325d0bbcb201a1a5983a971c27f25b7efd4969c60bcb40cf",
		"devin:resume":  "edf3b4368348b9133354c9183eed90727ac1f291eaef73a35e6127d85c8d04ba",
	}
}

func fixtureLaunchHashes() map[string]string {
	return map[string]string{
		"agy:new":                   "965e91943ebc47d81b82d2c67c1876d60b5c384a1ca6138d411217e5d19f1c6e",
		"agy:resume":                "57c177d4a2764f1dec3dbe1375a417abd154d33480be1b35bbe48d9e246b768a",
		"claude:new":                "be07b780f2fcfc6af851f0987af2cddf1f98d2c6b08ae00492f5dce2940e9269",
		"claude:resume":             "a0e33b6d50aadeb5c4032063350cfd146bd88c578a3b4518dc3acc5100d0d40c",
		"codex:new":                 "86fa84727494a2b329b552c6a3d1b045139ea27668a0c96f73fd25af19402fb7",
		"codex:resume":              "a9cf32c80cf64399b7c0f6b10240d4a1e14ba466d7669d16fc37e05bf07e2136",
		"devin:new":                 "0c777a563cb94c0c42f0863b1ded98a3eb0cfa64eb2a77722b53bb96012df918",
		"devin:resume":              "e22fe3c087e84d382f6185cffd8aebb2c09fffac74533e1391c034eacee21122",
		"panemux-fixture-agent:new": "3e7912826ad72904c830f480b7e2bb59e9399526bc0b1e14135019aacdccb54c",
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
	svc := composedTaskService(taskServiceTestOptions{}, nil, func(context.Context, string) ([]byte, error) {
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
