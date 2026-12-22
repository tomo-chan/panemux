package app

import (
	"sync"

	"panemux/internal/agent"
	"panemux/internal/session"
)

// This file keeps the script-fixture tests written against the pre-move
// task-core helpers readable. The helpers are test-only adapters over the
// application service's composer; production code does not use them.

type launchMode = LaunchMode

const (
	launchNew    = LaunchNew
	launchResume = LaunchResume
)

const maxPromptBytes = MaxPromptBytes

const (
	RefusedNoClaude = "no-claude"
	RefusedNoCodex  = "no-codex"
	RefusedNoDevin  = "no-devin"
)

type launchParams struct {
	agent          string
	mode           launchMode
	sessionID      string
	tmuxSession    string
	cwd            string
	prompt         string
	tag            string
	reuseSession   bool
	handoverTenths int
}

var (
	launchComposerOnce sync.Once
	launchComposer     *LaunchComposer
	errLaunchComposer  error
)

func testLaunchComposer(t interface{ Helper() }) (*LaunchComposer, error) {
	t.Helper()
	launchComposerOnce.Do(func() {
		launchComposer, errLaunchComposer = ComposeLaunch(agent.DriverRegistrations(), session.ValidateRemotePath)
	})
	return launchComposer, errLaunchComposer
}

func buildLaunchScript(p launchParams) (string, error) {
	composer, err := testLaunchComposer(testHelper{})
	if err != nil {
		return "", err
	}
	return composer.BuildScript(LaunchParams{
		Agent: p.agent, Mode: p.mode, SessionID: p.sessionID, TmuxSession: p.tmuxSession,
		CWD: p.cwd, Prompt: p.prompt, Tag: p.tag, ReuseSession: p.reuseSession,
		HandoverTenths: p.handoverTenths,
	})
}

func parseLaunchOutput(out []byte) error {
	composer, err := testLaunchComposer(testHelper{})
	if err != nil {
		return err
	}
	return composer.ParseOutput(out)
}

type testHelper struct{}

func (testHelper) Helper() {}

// tmuxSessionForTask is the test input for an agent whose launch uses the
// first eight session-ID characters. The driver owns the production rule.
func tmuxSessionForTask(sessionID string) string {
	return "task-" + sessionID[:8]
}
