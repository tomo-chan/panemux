package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agydriver "panemux/internal/adapters/drivers/agy"
	"panemux/internal/agent"
)

const agyConversationA = "01a0e2b9-d054-4cc2-9278-a5e25ebcc524"

// stubAgy records its arguments and working directory, as the other agent
// stand-ins do.
const stubAgy = `#!/bin/sh
printf '%s\0' "$@" > "$STUB_LOG/agy.args"
pwd > "$STUB_LOG/agy.pwd"
`

func (h stubHost) withAgy(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(filepath.Dir(h.bin), "agy-bin")
	require.NoError(t, os.Mkdir(dir, 0o700))
	writeExecutable(t, filepath.Join(dir, "agy"), stubAgy)
	return dir
}

func agyParams(t *testing.T, mode launchMode, cwd, prompt string) launchParams {
	t.Helper()
	p := launchParams{agent: agydriver.AgentID, mode: mode, cwd: cwd, prompt: prompt, tag: testTag}
	if mode == launchResume {
		p.sessionID = agyConversationA
		p.tmuxSession = agydriver.Driver{}.TmuxSessionFor(agyConversationA)
	} else {
		p.tmuxSession = "task-0a1b2c3d"
	}
	return p
}

// A new agy task: the first instruction is the value of --prompt-interactive
// in its equals form, so even a leading "-" cannot become another option.
// agy chooses the conversation ID itself.
func TestLaunchScript_NewAgyTask(t *testing.T) {
	h := newStubHost(t, true, false)
	agyDir := h.withAgy(t)
	cwd := t.TempDir()
	script, err := buildLaunchScript(agyParams(t, launchNew, cwd, hostilePrompt))
	require.NoError(t, err)

	shell := filepath.Join(h.tmp, "login-shell")
	writeExecutable(t, shell, "#!/bin/sh\necho '"+filepath.Join(agyDir, "agy")+"'\n")
	require.NoError(t, parseLaunchOutput(h.run(t, script, shell)))

	assert.Equal(t, []string{"--prompt-interactive=" + hostilePrompt}, h.args(t, "agy.args"))
	assert.Equal(t, []string{cwd}, h.lines(t, "agy.pwd"))
	tmuxArgs := h.args(t, "tmux.args")
	require.GreaterOrEqual(t, len(tmuxArgs), 9)
	assert.Equal(t,
		[]string{"new-session", "-d", "-s", "task-0a1b2c3d", "-P", "-F", "#{pane_id}", "--", "sh"},
		tmuxArgs[:9])
	assert.NotContains(t, strings.Join(tmuxArgs, "\n"), "touch pwned")
	for _, name := range h.leftoverFiles(t) {
		assert.False(t, strings.HasPrefix(name, "panemux-task."), "prompt file %s left behind", name)
	}
	assert.NoFileExists(t, filepath.Join(h.log, "claude.args"))
}

// Resuming passes the conversation ID in --resume=<id>: the root help names
// --resume as the alias of --conversation, and the equals form cannot be
// mistaken for an option or subcommand.
func TestLaunchScript_ResumeAgyTask(t *testing.T) {
	h := newStubHost(t, true, false)
	agyDir := h.withAgy(t)
	require.NoError(t, os.Symlink(filepath.Join(agyDir, "agy"), filepath.Join(h.bin, "agy")))
	cwd := t.TempDir()
	script, err := buildLaunchScript(agyParams(t, launchResume, cwd, ""))
	require.NoError(t, err)

	require.NoError(t, parseLaunchOutput(h.run(t, script, "/bin/false")))

	assert.Equal(t, []string{"--resume=" + agyConversationA}, h.args(t, "agy.args"))
	assert.Equal(t, []string{cwd}, h.lines(t, "agy.pwd"))
	assert.Equal(t, "task-01a0e2b9", h.args(t, "tmux.args")[3], "named after the first eight UUID characters")
	assert.Empty(t, h.leftoverFiles(t))
}

func TestLaunchScript_NoAgyOnTheHost(t *testing.T) {
	for _, mode := range []launchMode{launchNew, launchResume} {
		t.Run(string(mode), func(t *testing.T) {
			h := newStubHost(t, true, true)
			prompt := "hello"
			if mode == launchResume {
				prompt = ""
			}
			script, err := buildLaunchScript(agyParams(t, mode, t.TempDir(), prompt))
			require.NoError(t, err)

			err = parseLaunchOutput(h.run(t, script, "/bin/false"))

			var launchErr *LaunchError
			require.ErrorAs(t, err, &launchErr)
			assert.Equal(t, "no-agy", launchErr.Code)
			assert.Equal(t, "agy was not found on the host", launchErr.Error())
			assert.NoFileExists(t, filepath.Join(h.log, "claude.args"), "claude is never run in agy's place")
			assert.NoFileExists(t, filepath.Join(h.log, "agy.args"))
			assert.Empty(t, h.leftoverFiles(t))
		})
	}
}

func TestBuildLaunchScript_AgyAgentRules(t *testing.T) {
	_, err := buildLaunchScript(agyParams(t, launchNew, "/workspace/user/project", "hello"))
	require.NoError(t, err, "a new agy task has no session ID: agy picks its own")

	p := agyParams(t, launchNew, "/workspace/user/project", "hello")
	p.sessionID = agyConversationA
	_, err = buildLaunchScript(p)
	assert.ErrorIs(t, err, ErrInvalidLaunch, "a new agy task cannot be given a session ID")

	for _, id := range []string{"bad;id", "-leading", "", "my-named-conversation", agyConversationA + "x"} {
		p = agyParams(t, launchResume, "/workspace/user/project", "")
		p.sessionID = id
		_, err = buildLaunchScript(p)
		assert.ErrorIs(t, err, ErrInvalidLaunch, id)
	}
}

// The service starts a new agy task without a task ID: the conversation ID
// is recorded once a collection sees the conversation agy chose.
func TestLaunch_AgyTaskHasNoSessionIDYet(t *testing.T) {
	var scripts []string
	svc := newTestService(testOptions{
		Rand: launchRand(),
		RunLocal: func(_ context.Context, script string) ([]byte, error) {
			scripts = append(scripts, script)
			return []byte("::panemux-launch ok\n"), nil
		},
	})
	defer svc.Close()

	got, err := svc.Launch(context.Background(), LaunchRequest{
		Agent: agydriver.AgentID, CWD: "/workspace/user/project", Prompt: "fix the tests",
	})

	require.NoError(t, err)
	assert.Equal(t, Launched{TmuxSession: "task-0f0e0d0c"}, got)
	require.Len(t, scripts, 1)
	assert.Contains(t, scripts[0], "agent='agy'")
	assert.Contains(t, scripts[0], "mode='new'")
	assert.Contains(t, scripts[0], "sid=''")
}

// A host whose probe did not find agy refuses launch and resume before a
// script or resume lookup runs, and reports launch and resume cli_missing.
func TestLaunchAndResume_AgyCLIMissingOnTheHostIsRefusedBeforeAnythingRuns(t *testing.T) {
	host := &probedLaunchHost{probeHost: probeHost{
		collection: minimalOutput("s"),
		probe:      probeAnswer("cli agy missing"),
	}}
	svc := newTestService(testOptions{RunLocal: host.run})
	defer svc.Close()
	collectAndProbe(svc)

	for _, capability := range []agent.Capability{agent.Launch, agent.Resume} {
		got := availabilityOf(svc.Availability(""), agent.ID(agydriver.AgentID), capability)
		assert.Equal(t, Unavailable, got.Status, capability)
		assert.Equal(t, ReasonCLIMissing, got.Reason, capability)
		assert.Equal(t, "agy is not on PATH or in a login shell's PATH", got.Detail, capability)
	}

	_, err := svc.Launch(context.Background(), LaunchRequest{Agent: agydriver.AgentID, CWD: "/w", Prompt: "go"})
	var refused *LaunchError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, "no-agy", refused.Code)
	assert.EqualError(t, err, "agy was not found on the host")

	_, err = svc.Resume(context.Background(), "", agydriver.AgentID, agyConversationA)
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, "no-agy", refused.Code)

	launches, collects, _ := host.counts()
	assert.Equal(t, 0, launches)
	assert.Equal(t, 1, collects, "the missing-CLI resume is refused before its lookup collection")
}

func TestAgents_AgyLaunchNote(t *testing.T) {
	for _, info := range Agents(agent.Registrations()) {
		if string(info.ID) == agydriver.AgentID {
			assert.Contains(t, info.Notes.Launch, "Antigravity CLI chooses its conversation ID")
			return
		}
	}
	require.Fail(t, "agy is not registered")
}
