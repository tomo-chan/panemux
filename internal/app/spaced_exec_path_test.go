package app

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	domainagent "panemux/internal/domain/agent"
	"panemux/internal/homedir"
)

const (
	spacedExecClaudeHelper = "/Applications/Claude.app/Contents/Frameworks/Claude Helper.app/Contents/MacOS/Claude Helper"
	spacedExecClaudeApp    = "/Applications/Claude.app/Contents/MacOS/Claude"
	spacedExecDesktopCLI   = "/Users/demo/home dir with spaces/Library/Application Support/Claude/claude-code-fixed/a/" +
		"claude.app/Contents/MacOS/claude"
	spacedExecCLI         = "/Users/demo home/.local/share/claude/versions/2.1.3"
	spacedExecCodexHelper = "/Applications/ChatGPT.app/Contents/Frameworks/" +
		"Codex Framework.framework/Versions/A/Helpers/Codex (Aperitif).app/Contents/MacOS/Codex (Aperitif)"
	spacedExecCodexUse = "/Applications/ChatGPT.app/Contents/Frameworks/" +
		"Codex Computer Use.app/Contents/MacOS/SkyComputerUseService"
	spacedExecCodex   = "/Users/demo/home dir with spaces/.local/bin/codex"
	spacedExecNodeCLI = "/home/demo/home dir with spaces/.npm/lib/node_modules/@anthropic-ai/claude-code/cli.js"
	spacedExecLink    = "/home/demo/codex projects/bin/codex"
	spacedExecTarget  = "/opt/codex/bin/codex"
)

// The executable path, not whitespace-separated pieces of ps's command
// column, decides whether a process is an agent. The paths are placeholders;
// their shapes are the desktop application helpers and desktop Claude Code
// installation reported in issue #629.
func TestBuildTasks_ExecutablePathsWithSpacesDecideTheAgent(t *testing.T) {
	raw, err := parseCollectOutput(spacedExecutableCollectionOutput(), collectPlan.full)
	require.NoError(t, err)
	tasks := buildTasks("", raw, collectedAt)

	ids := map[string]State{}
	for _, task := range tasks {
		ids[task.ID] = task.State
	}
	assert.Equal(t, map[string]State{
		"local:claude:desktop-session": domainagent.StateIdle,
		"local:claude:pid-504":         domainagent.StateUnknown,
		"local:claude:pid-505":         domainagent.StateUnknown,
		"local:codex:pid-513":          domainagent.StateRun,
		"local:codex:pid-514":          domainagent.StateRun,
	}, ids, "desktop application internals are no tasks, while CLIs below paths with spaces are")
	assert.Equal(t, "/workspace/user/project", findTask(t, tasks, "local:claude:desktop-session").CWD)
	assert.Equal(t, "/workspace/user/spaced claude", findTask(t, tasks, "local:claude:pid-504").CWD)
	assert.Equal(t, "/workspace/user/node script", findTask(t, tasks, "local:claude:pid-505").CWD)
	assert.Equal(t, "/workspace/user/spaced codex", findTask(t, tasks, "local:codex:pid-513").CWD)
	assert.Equal(t, "/workspace/user/symlinked codex", findTask(t, tasks, "local:codex:pid-514").CWD)
}

func spacedExecutableCollectionOutput() []byte {
	return fullOutput(
		collectHeader,
		"::now "+strconv.FormatInt(hostNow, 10),
		"::section claude/state",
		"::file 502.json",
		`{"pid":502,"sessionId":"desktop-session","cwd":"/workspace/user/project","status":"idle"}`,
		"::section ps",
		"501 1 "+spacedExecClaudeHelper+" --type=renderer",
		"502 1 "+spacedExecDesktopCLI+" --args-from-env",
		"503 1 "+spacedExecClaudeApp,
		"504 1 "+spacedExecCLI,
		"511 1 "+spacedExecCodexHelper+" --type=utility",
		"512 1 "+spacedExecCodexUse,
		"513 1 "+spacedExecCodex,
		"505 1 node "+spacedExecNodeCLI,
		"506 1 node "+spacedExecNodeCLI,
		"514 1 "+spacedExecLink,
		"515 1 "+spacedExecLink,
		"::section exe",
		"501 "+spacedExecClaudeHelper,
		"502 "+spacedExecDesktopCLI,
		"503 "+spacedExecClaudeApp,
		"504 "+spacedExecCLI,
		"511 "+spacedExecCodexHelper,
		"512 "+spacedExecCodexUse,
		"513 "+spacedExecCodex,
		"505 /usr/bin/node",
		"506 /usr/bin/node",
		"514 "+spacedExecTarget,
		"515 "+spacedExecTarget,
		"::section cwd",
		"502 /workspace/user/project",
		"504 /workspace/user/spaced claude",
		"513 /workspace/user/spaced codex",
		"505 /workspace/user/node script",
		"514 /workspace/user/symlinked codex",
		"515 /workspace/user/ambiguous codex",
		"::section argv",
		"505 "+hexArgv("node", spacedExecNodeCLI),
		"514 "+hexArgv(spacedExecLink),
		"::end",
	)
}

// The cwd/env prefilter uses the same executable path: it neither probes the
// desktop application's helper nor misses a CLI installed below a path with
// spaces. A fake Darwin ps/lsof pair makes the probe's filter observable.
func TestRunLocal_PrefilterUsesExecutablePathsWithSpaces(t *testing.T) {
	homedir.SetForTest(t, t.TempDir())
	bin := t.TempDir()
	data := t.TempDir()
	const (
		helper     = "/Applications/Claude.app/Contents/Frameworks/Claude Helper.app/Contents/MacOS/Claude Helper"
		desktopCLI = "/Users/demo/home dir with spaces/Library/Application Support/Claude/claude-code-fixed/a/" +
			"claude.app/Contents/MacOS/claude"
		spacedCodex = "/Users/demo/home dir with spaces/.local/bin/codex"
	)
	list := strings.Join([]string{
		"501 1 " + helper + " --type=renderer",
		"502 1 " + desktopCLI + " --args-from-env",
		"503 1 " + spacedCodex,
		"504 1 sh /Users/demo/tools/bin/claude 30",
	}, "\n") + "\n"
	withoutPPID := strings.Join([]string{
		"501 " + helper + " --type=renderer",
		"502 " + desktopCLI + " --args-from-env",
		"503 " + spacedCodex,
		"504 sh /Users/demo/tools/bin/claude 30",
	}, "\n") + "\n"
	executables := strings.Join([]string{
		"501 " + helper,
		"502 " + desktopCLI,
		"503 " + spacedCodex,
		"504 /bin/sh",
	}, "\n") + "\n"
	for name, contents := range map[string]string{
		"list": list, "without-ppid": withoutPPID, "executables": executables,
	} {
		require.NoError(t, os.WriteFile(filepath.Join(data, name), []byte(contents), 0o600))
	}

	installPrefilterFakeDarwinTools(t, bin, data)

	out, err := runLocal(t.Context(), attentionScript)
	require.NoError(t, err)
	raw, err := parseCollectOutput(out, collectPlan.live)
	require.NoError(t, err)

	assert.Equal(t, map[int]string{
		502: "/workspace/user/desktop cli",
		503: "/workspace/user/spaced codex",
		504: "/workspace/user/script cli",
	}, raw.ProcessCWDs)
}

// A newline in a Linux cwd is process-controlled output. It is dropped rather
// than becoming lines of the collection protocol; in particular it cannot
// supply a premature ::end that makes the host's whole collection fail.
func TestRunLocal_LinuxCwdWithControlCharactersIsDropped(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the /proc cwd probe runs only on Linux")
	}
	homedir.SetForTest(t, t.TempDir())
	bin := t.TempDir()
	data := t.TempDir()
	for name, contents := range map[string]string{
		"list": "401 1 /opt/codex/bin/codex\n",
		"pids": "401\n",
	} {
		require.NoError(t, os.WriteFile(filepath.Join(data, name), []byte(contents), 0o600))
	}
	writeExecutable(t, filepath.Join(bin, "ps"), `#!/bin/sh
d='`+data+`'
case "$*" in
"-U "*" -o pid=,ppid=,command=") cat "$d/list" ;;
"-U "*" -o pid=) cat "$d/pids" ;;
"-U "*" -o pid=,etime=,command=") exit 0 ;;
*) exit 0 ;;
esac
`)
	writeExecutable(t, filepath.Join(bin, "readlink"), `#!/bin/sh
case $1 in
/proc/401/exe) printf '/opt/codex/bin/codex\n' ;;
/proc/401/cwd) printf '/cwd/a\n::end\nb\n' ;;
*) exit 1 ;;
esac
`)
	writeExecutable(t, filepath.Join(bin, "tmux"), "#!/bin/sh\nexit 0\n")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	out, err := runLocal(t.Context(), attentionScript)
	require.NoError(t, err)
	raw, err := parseCollectOutput(out, collectPlan.live)
	require.NoError(t, err)
	assert.Empty(t, raw.ProcessCWDs)
}

// macOS lsof prints a newline in a filename as the two characters `\n`.
// The logical cwd still contains a control character, so the row is dropped;
// an escaped lsof representation must not bypass the same rule as /proc.
func TestRunLocal_DarwinEncodedControlCwdIsDropped(t *testing.T) {
	homedir.SetForTest(t, t.TempDir())
	bin := t.TempDir()
	data := t.TempDir()
	rows := strings.Join([]string{
		"505 1 /opt/codex/bin/codex",
		"506 1 /opt/codex/bin/codex",
		"507 1 /opt/codex/bin/codex",
		"508 1 /opt/codex/bin/codex",
	}, "\n") + "\n"
	withoutPPIDRows := strings.Join([]string{
		"505 /opt/codex/bin/codex",
		"506 /opt/codex/bin/codex",
		"507 /opt/codex/bin/codex",
		"508 /opt/codex/bin/codex",
	}, "\n") + "\n"
	for name, contents := range map[string]string{
		"list":         rows,
		"without-ppid": withoutPPIDRows,
		"executables":  withoutPPIDRows,
	} {
		require.NoError(t, os.WriteFile(filepath.Join(data, name), []byte(contents), 0o600))
	}

	installPrefilterFakeDarwinTools(t, bin, data)

	out, err := runLocal(t.Context(), attentionScript)
	require.NoError(t, err)
	raw, err := parseCollectOutput(out, collectPlan.live)
	require.NoError(t, err)
	assert.Empty(t, raw.ProcessCWDs)
}

// installPrefilterFakeDarwinTools makes uname say Darwin and ps answer the
// process-list, command-only and comm forms collectScript uses. lsof reports
// a distinct cwd for every fixture process so the prefilter's choices are visible.
func installPrefilterFakeDarwinTools(t *testing.T, bin, data string) {
	t.Helper()
	writeExecutable(t, filepath.Join(bin, "ps"), `#!/bin/sh
d='`+data+`'
case "$*" in
"-U "*" -o pid=,ppid=,command=") cat "$d/list" ;;
"-U "*" -o pid=,command=") cat "$d/without-ppid" ;;
"-U "*" -o pid=,comm=") cat "$d/executables" ;;
"-U "*" -o pid=,etime=,command=") exit 0 ;;
*) exit 0 ;;
esac
`)
	writeExecutable(t, filepath.Join(bin, "lsof"), `#!/bin/sh
pids=
while [ "$#" -gt 0 ]; do
	if [ "$1" = -p ]; then pids=$2; shift 2; continue; fi
	shift
done
for pid in $(printf '%s' "$pids" | tr ',' ' '); do
	case $pid in
	501) printf 'p501\nfcwd\nn/workspace/user/helper\n' ;;
	502) printf 'p502\nfcwd\nn/workspace/user/desktop cli\n' ;;
	503) printf 'p503\nfcwd\nn/workspace/user/spaced codex\n' ;;
	504) printf 'p504\nfcwd\nn/workspace/user/script cli\n' ;;
	505) printf 'p505\nfcwd\nn/cwd/a\\n::end\\nb\n' ;;
	506) printf 'p506\nfcwd\nn/cwd/a\\tb\n' ;;
	507) printf 'p507\nfcwd\nn/cwd/a^Gb\n' ;;
	508) printf 'p508\nfcwd\nn/cwd/a\\x1fb\n' ;;
	esac
done
`)
	writeExecutable(t, filepath.Join(bin, "tmux"), "#!/bin/sh\nexit 0\n")
	writeExecutable(t, filepath.Join(bin, "uname"), "#!/bin/sh\necho Darwin\n")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}
