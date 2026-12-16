package tasks

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/agent"
)

// stubDevin records its arguments and working directory, as the claude and
// codex stand-ins do.
const stubDevin = `#!/bin/sh
printf '%s\0' "$@" > "$STUB_LOG/devin.args"
pwd > "$STUB_LOG/devin.pwd"
`

// withDevin adds a stand-in devin in a directory of its own, as a per-user
// install's bin directory is.
func (h stubHost) withDevin(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(filepath.Dir(h.bin), "devin-bin")
	require.NoError(t, os.Mkdir(dir, 0o700))
	writeExecutable(t, filepath.Join(dir, "devin"), stubDevin)
	return dir
}

func devinParams(t *testing.T, mode launchMode, cwd, prompt string) launchParams {
	t.Helper()
	p := launchParams{agent: AgentDevin, mode: mode, cwd: cwd, prompt: prompt, tag: testTag}
	if mode == launchResume {
		p.sessionID = devinSessionA
		p.tmuxSession = tmuxSessionForDevin(devinSessionA)
	} else {
		p.tmuxSession = "task-0a1b2c3d"
	}
	return p
}

// Devin picks a new session's slug itself once it runs. A launch therefore
// has no session ID, only a random tmux session name; a resume accepts only
// Devin CLI's session-ID shape and gets a deterministic tmux session name
// from a hash of the slug, since the slug itself can be 128 characters long.
func TestDevinLaunchAdapter(t *testing.T) {
	adapter := devinLaunch{}
	id, tmuxSession, err := adapter.newSession(bytes.NewReader([]byte{0x0f, 0x0e, 0x0d, 0x0c}))
	require.NoError(t, err)
	assert.Empty(t, id)
	assert.Equal(t, "task-0f0e0d0c", tmuxSession)
	_, _, err = adapter.newSession(bytes.NewReader(nil))
	assert.Error(t, err)

	assert.True(t, adapter.validNewSessionID(""))
	assert.False(t, adapter.validNewSessionID(devinSessionA), "a new devin task cannot be pinned to a session ID")

	for _, id := range []string{"persistent-boursin", "abc123", "ABC_123-x", strings.Repeat("a", 128)} {
		assert.True(t, adapter.validSessionID(id), id)
	}
	for _, id := range []string{
		"", "-leading", "_leading", "bad id", "bad;id", "bad/id", ".hidden", strings.Repeat("a", 129),
	} {
		assert.False(t, adapter.validSessionID(id), id)
	}

	assert.Equal(t, "task-c810dc23", adapter.tmuxSessionFor("persistent-boursin"))
	assert.Equal(t, "task-6ca13d52", adapter.tmuxSessionFor("abc123"))
	assert.Len(t, adapter.tmuxSessionFor(strings.Repeat("a", 128)), 13)
	assert.Regexp(t, validTmuxSessionName, adapter.tmuxSessionFor(strings.Repeat("a", 128)))
	assert.Equal(t,
		"Devin CLI chooses its session ID once it has started its session, so the labels are recorded once devin "+
			"has started its session. If it stops at a start-up screen, open the task's pane to answer it.",
		adapter.note())
	assert.Nil(t, adapter.refusals())
	assert.Equal(t, `  run='cd -- "$4" || exit 1; exec "$2" -- "$1"'`, adapter.newCommand())
	assert.Equal(t, `  resume='cd -- "$1" || exit 1; exec "$2" "--resume=$3"'`, adapter.resumeCommand())
}

func TestTmuxSessionForDevin(t *testing.T) {
	assert.Equal(t, "task-c810dc23", tmuxSessionForDevin("persistent-boursin"))
	assert.Equal(t, "task-6ca13d52", tmuxSessionForDevin("abc123"))
	assert.Regexp(t, validTmuxSessionName, tmuxSessionForDevin(strings.Repeat("a", 128)))
}

// A new devin task: the first instruction is devin's single argument after
// "--" (devin parses an unguarded leading "-" as an option), and devin
// starts in the working directory. Devin chooses the session ID itself.
func TestLaunchScript_NewDevinTask(t *testing.T) {
	h := newStubHost(t, true, false)
	devinDir := h.withDevin(t)
	cwd := t.TempDir()
	script, err := buildLaunchScript(devinParams(t, launchNew, cwd, hostilePrompt))
	require.NoError(t, err)

	shell := filepath.Join(h.tmp, "login-shell")
	writeExecutable(t, shell, "#!/bin/sh\necho '"+filepath.Join(devinDir, "devin")+"'\n")
	require.NoError(t, parseLaunchOutput(h.run(t, script, shell)))

	assert.Equal(t, []string{"--", hostilePrompt}, h.args(t, "devin.args"))
	assert.Equal(t, []string{cwd}, h.lines(t, "devin.pwd"))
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

// Resuming passes the session ID in --resume=<id>: devin's --resume takes an
// optional value, and a subcommand-shaped separate value such as "list" is
// parsed as that subcommand instead.
func TestLaunchScript_ResumeDevinTask(t *testing.T) {
	h := newStubHost(t, true, false)
	devinDir := h.withDevin(t)
	require.NoError(t, os.Symlink(filepath.Join(devinDir, "devin"), filepath.Join(h.bin, "devin")))
	cwd := t.TempDir()
	script, err := buildLaunchScript(devinParams(t, launchResume, cwd, ""))
	require.NoError(t, err)

	require.NoError(t, parseLaunchOutput(h.run(t, script, "/bin/false")))

	assert.Equal(t, []string{"--resume=" + devinSessionA}, h.args(t, "devin.args"))
	assert.Equal(t, []string{cwd}, h.lines(t, "devin.pwd"))
	assert.Equal(t, "task-c810dc23", h.args(t, "tmux.args")[3], "named deterministically from the session ID")
	assert.Empty(t, h.leftoverFiles(t))
}

func TestLaunchScript_NoDevinOnTheHost(t *testing.T) {
	for _, mode := range []launchMode{launchNew, launchResume} {
		t.Run(string(mode), func(t *testing.T) {
			h := newStubHost(t, true, true)
			prompt := "hello"
			if mode == launchResume {
				prompt = ""
			}
			script, err := buildLaunchScript(devinParams(t, mode, t.TempDir(), prompt))
			require.NoError(t, err)

			err = parseLaunchOutput(h.run(t, script, "/bin/false"))

			var launchErr *LaunchError
			require.ErrorAs(t, err, &launchErr)
			assert.Equal(t, RefusedNoDevin, launchErr.Code)
			assert.Equal(t, "devin was not found on the host", launchErr.Error())
			assert.NoFileExists(t, filepath.Join(h.log, "claude.args"), "claude is never run in devin's place")
			assert.NoFileExists(t, filepath.Join(h.log, "devin.args"))
			assert.Empty(t, h.leftoverFiles(t))
		})
	}
}

func TestBuildLaunchScript_DevinAgentRules(t *testing.T) {
	_, err := buildLaunchScript(devinParams(t, launchNew, "/workspace/user/project", "hello"))
	require.NoError(t, err, "a new devin task has no session ID: devin picks its own")

	p := devinParams(t, launchNew, "/workspace/user/project", "hello")
	p.sessionID = devinSessionA
	_, err = buildLaunchScript(p)
	assert.ErrorIs(t, err, ErrInvalidLaunch, "a new devin task cannot be given a session ID")

	for _, id := range []string{"bad;id", "-leading", "", strings.Repeat("a", 129)} {
		p = devinParams(t, launchResume, "/workspace/user/project", "")
		p.sessionID = id
		_, err = buildLaunchScript(p)
		assert.ErrorIs(t, err, ErrInvalidLaunch, id)
	}
}

// The service starts a new devin task without a task ID: the session ID is
// recorded once a collection sees the session devin chose.
func TestLaunch_DevinTaskHasNoSessionIDYet(t *testing.T) {
	var scripts []string
	svc := New(Options{
		Rand: launchRand(),
		RunLocal: func(_ context.Context, script string) ([]byte, error) {
			scripts = append(scripts, script)
			return []byte("::panemux-launch ok\n"), nil
		},
	})
	defer svc.Close()

	got, err := svc.Launch(context.Background(), LaunchRequest{
		Agent: AgentDevin, CWD: "/workspace/user/project", Prompt: "fix the tests",
	})

	require.NoError(t, err)
	assert.Equal(t, Launched{TmuxSession: "task-0f0e0d0c"}, got)
	require.Len(t, scripts, 1)
	assert.Contains(t, scripts[0], "agent='devin'")
	assert.Contains(t, scripts[0], "mode='new'")
}

// A stopped Devin session found in devin/sessions resumes in its recorded
// working directory, in the deterministic tmux session of its slug.
func TestResume_RunsDevinForAStoppedTaskInItsRecordedDirectory(t *testing.T) {
	collection := fullOutput(
		"::panemux-tasks v2",
		"::now 1000",
		"::section devin/sessions",
		"990\t"+devinSessionA+"\t900\t0\t0\t0\t/workspace/user/project",
		"::end",
	)
	var scripts []string
	svc := New(Options{
		Rand: launchRand(),
		RunLocal: func(_ context.Context, script string) ([]byte, error) {
			if strings.Contains(script, "::panemux-launch") {
				scripts = append(scripts, script)
				return []byte("::panemux-launch ok\n"), nil
			}
			return collection, nil
		},
	})
	defer svc.Close()

	got, err := svc.Resume(context.Background(), "", AgentDevin, devinSessionA)

	require.NoError(t, err)
	assert.Equal(t, Launched{
		TaskID: "local:devin:" + devinSessionA, SessionID: devinSessionA, TmuxSession: "task-c810dc23",
	}, got)
	require.Len(t, scripts, 1)
	assert.Contains(t, scripts[0], "agent='devin'")
	assert.Contains(t, scripts[0], "mode='resume'")
	assert.Contains(t, scripts[0], "sid='"+devinSessionA+"'")
}

// A stopped Devin task offers resume once the devin CLI is probed. Its
// summary action is present but unavailable until collection finds its log.
func TestTaskActions_DevinStoppedTaskResumes(t *testing.T) {
	host := &probeHost{
		collection: minimalOutput("s"),
		probe:      probeAnswer("cli claude found", "cli codex found", "cli devin found"),
	}
	svc := New(Options{RunLocal: host.run})
	defer svc.Close()
	collectAndProbe(svc)

	got := svc.TaskActions(Task{
		Agent: AgentDevin, SessionID: devinSessionA, CWD: "/workspace/user/project", State: StateStop,
	})
	assert.Equal(t, availableAction, got.Resume)
	assert.Equal(t, sessionInfoMissingAction("the conversation log has not been found"), got.Summary)

	host.probe = probeAnswer("cli claude found", "cli codex found", "cli devin missing")
	svc.reprobe("")
	svc.probeRuns.Wait()
	got = svc.TaskActions(Task{
		Agent: AgentDevin, SessionID: devinSessionA, CWD: "/workspace/user/project", State: StateStop,
	})
	require.NotNil(t, got.Resume)
	assert.Equal(t, Unavailable, got.Resume.Status)
	assert.Equal(t, ReasonCLIMissing, got.Resume.Reason)
	assert.Equal(t, "devin is not on PATH or in a login shell's PATH", got.Resume.Detail)
}

func TestAgents_DevinLaunchNote(t *testing.T) {
	for _, info := range Agents() {
		if info.ID == agent.Devin {
			assert.Contains(t, info.Notes.Launch, "Devin CLI chooses its session ID once it has started its session")
			return
		}
	}
	require.Fail(t, "devin is not registered")
}
