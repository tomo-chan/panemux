package agmsg

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"panemux/internal/host"
	"panemux/internal/hostexec"
	"panemux/internal/hosttools"
)

// sshdExecConn runs a command the way sshd runs an exec request: through the
// account's shell with -c (no login, so no profile), with sshd's minimal PATH,
// and with only stdout returned. node and sqlite3 sit in a directory only the
// login profile adds to PATH, as with Homebrew, nvm or ~/.local/bin (issue #537).
type sshdExecConn struct {
	hostexec.Conn
	banner string // what an rc file prints on stdout before the command runs
	env    []string
}

type exitStatusError struct{ err *exec.ExitError }

func (e exitStatusError) Error() string   { return e.err.Error() }
func (e exitStatusError) ExitStatus() int { return e.err.ExitCode() }

func (c sshdExecConn) Run(ctx context.Context, command string, stdin io.Reader) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", c.banner+command) //nolint:gosec // test SSH exec boundary
	cmd.Env = c.env
	cmd.Stdin = stdin
	out, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return out, exitStatusError{exit}
	}
	return out, err //nolint:wrapcheck // the fake mirrors CommandConn's raw error
}

func (sshdExecConn) Close() error { return nil }

// loginOnlyHost builds a HOME whose ~/.profile is the only place node and
// sqlite3 become reachable, and a PATH holding just the base tools.
func loginOnlyHost(t *testing.T) (home string, env []string) {
	t.Helper()
	home = t.TempDir()
	base := filepath.Join(home, "base-bin")
	login := filepath.Join(home, "login-bin")
	require.NoError(t, os.Mkdir(base, 0o700))
	require.NoError(t, os.Mkdir(login, 0o700))
	for _, tool := range []string{"sh", "bash", "tar", "mktemp", "rm", "sed", "tail", "cat", "mkdir", "chmod", "id"} {
		path, err := exec.LookPath(tool)
		require.NoError(t, err)
		require.NoError(t, os.Symlink(path, filepath.Join(base, tool)))
	}
	for _, tool := range []string{"node", "sqlite3"} {
		//nolint:gosec // test executable
		require.NoError(t, os.WriteFile(filepath.Join(login, tool), []byte("#!/bin/sh\nexit 0\n"), 0o700))
	}
	profile := "PATH=\"${PATH:+$PATH:}" + login + "\"; export PATH\n"
	require.NoError(t, os.WriteFile(filepath.Join(home, ".profile"), []byte(profile), 0o600))
	return home, []string{"HOME=" + home, "PATH=" + base, "SHELL=/bin/sh"}
}

func sshdPool(t *testing.T, conn sshdExecConn) *hostexec.Pool {
	t.Helper()
	pool := hostexec.New(hostexec.Options{
		Hosts: func() []string { return []string{"remote"} },
		Dial:  func(string) (hostexec.Conn, error) { return conn, nil },
	})
	t.Cleanup(pool.Close)
	return pool
}

const loginNodeInstaller = `set -eu
command -v node >/dev/null
command -v sqlite3 >/dev/null
mkdir -p "$HOME/.agents/skills/agmsg/scripts"
printf '#!/bin/sh\ncommand -v node >/dev/null || exit 127\n' > "$HOME/.agents/skills/agmsg/scripts/api.sh"
chmod +x "$HOME/.agents/skills/agmsg/scripts/api.sh"
printf '%s\n' '` + TestedAgmsgVersion + `' > "$HOME/.agents/skills/agmsg/VERSION"
printf 'owned\n' > "$HOME/.agents/skills/agmsg/.agmsg"
`

func TestRemoteInstallUsesTheLoginShellPathWhenTheExecChannelLacksNode(t *testing.T) {
	home, env := loginOnlyHost(t)
	pool := sshdPool(t, sshdExecConn{env: env})
	archive := installerFixture(t, loginNodeInstaller)
	tool := NewTool(ToolOptions{Execution: pool, Input: pool,
		Archive: func(context.Context) ([]byte, error) { return archive, nil }})

	require.NoError(t, hosttools.CheckPrerequisites(context.Background(), tool.Prerequisites("remote")),
		"node and sqlite3 on the login PATH satisfy the prerequisite check")
	state, err := tool.Install(context.Background(), "remote")
	require.NoError(t, err)
	require.Equal(t, hosttools.Installed, state.Status)
	require.Equal(t, TestedAgmsgVersion, state.Version)

	client := NewRemoteAgmsgClient("remote", filepath.Join(home, ".agents", "skills", "agmsg"),
		host.Bind(pool, "remote"))
	_, err = client.Since(context.Background(), "team", "", 10)
	require.NoError(t, err, "the relay finds node through the same login PATH")
}

func TestRemoteInstallStillReportsCommandsMissingEverywhere(t *testing.T) {
	_, env := loginOnlyHost(t)
	pool := sshdPool(t, sshdExecConn{env: append(env[:2:2], "SHELL=/nonexistent/shell")})
	tool := NewTool(ToolOptions{Execution: pool, Input: pool,
		Archive: func(context.Context) ([]byte, error) { return nil, nil }})

	err := hosttools.CheckPrerequisites(context.Background(), tool.Prerequisites("remote"))
	require.ErrorContains(t, err, "Missing node; install it on this host.")
	require.ErrorContains(t, err, "Missing sqlite3; install it on this host.")
}

func TestRemoteCheckIgnoresWhatAnRcFilePrintsFirst(t *testing.T) {
	_, env := loginOnlyHost(t)
	for _, banner := range []string{"printf 'Welcome\\n'; ", "printf 'installed\\n1.0.0\\n'; ", "printf 'no newline'; "} {
		pool := sshdPool(t, sshdExecConn{env: env, banner: banner})
		tool := NewTool(ToolOptions{Execution: pool, Input: pool,
			Archive: func(context.Context) ([]byte, error) { return installerFixture(t, loginNodeInstaller), nil }})
		require.Equal(t, hosttools.Missing, tool.Check(context.Background(), "remote").Status, banner)
		state, err := tool.Install(context.Background(), "remote")
		require.NoError(t, err, banner)
		require.Equal(t, hosttools.Installed, state.Status, banner)
		require.NoError(t, os.RemoveAll(filepath.Join(env[0][len("HOME="):], ".agents")))
	}
}

func TestRemoteInstallerFailureKeepsExitAndOutputTail(t *testing.T) {
	_, env := loginOnlyHost(t)
	pool := sshdPool(t, sshdExecConn{env: env})
	noisy := "i=0; while [ $i -lt 400 ]; do echo \"progress line $i\"; i=$((i+1)); done\n" +
		"echo 'install.sh: cannot write ~/.agents' >&2; exit 7\n"
	archive := installerFixture(t, noisy)
	tool := NewTool(ToolOptions{Execution: pool, Input: pool,
		Archive: func(context.Context) ([]byte, error) { return archive, nil }})

	_, err := tool.Install(context.Background(), "remote")
	require.ErrorContains(t, err, "agmsg installer")
	require.ErrorContains(t, err, "exit status 7")
	require.ErrorContains(t, err, "install.sh: cannot write ~/.agents")
	require.NotContains(t, err.Error(), "progress line 0\n", "only the output tail is kept")
	require.Less(t, len(err.Error()), installerOutputTail+200)
	exact := bytes.Repeat([]byte("a"), installerOutputTail)
	require.Equal(t, string(exact), outputTail(exact), "output at the exact tail limit is not truncated")

	multi := bytes.Repeat([]byte("あ"), installerOutputTail)
	trimmed := outputTail(multi)
	require.True(t, strings.HasPrefix(trimmed, "..."))
	require.Equal(t, strings.ToValidUTF8(trimmed, ""), trimmed, "trimmed output stays valid UTF-8")
	require.Equal(t, "...", outputTail(bytes.Repeat([]byte{0x80}, installerOutputTail+1)),
		"all-continuation tail empties cleanly without panicking")
}

func TestRemoteUpdateAndRelayProbesUnderRcBannerAndLoginPath(t *testing.T) {
	home, env := loginOnlyHost(t)
	pool := sshdPool(t, sshdExecConn{env: env, banner: "printf 'rc banner\\n'; "})
	archive := installerFixture(t, loginNodeInstaller)
	tool := NewTool(ToolOptions{Execution: pool, Input: pool,
		Archive: func(context.Context) ([]byte, error) { return archive, nil }})

	state, err := tool.Install(context.Background(), "remote")
	require.NoError(t, err)
	require.Equal(t, hosttools.Installed, state.Status)

	versionFile := filepath.Join(home, ".agents", "skills", "agmsg", "VERSION")
	require.NoError(t, os.WriteFile(versionFile, []byte("1.0.0\n"), 0o600))
	require.Equal(t, hosttools.Outdated, tool.Check(context.Background(), "remote").Status)

	state, err = tool.Update(context.Background(), "remote")
	require.NoError(t, err)
	require.Equal(t, hosttools.Installed, state.Status)
	require.Equal(t, TestedAgmsgVersion, state.Version)

	bound := host.Bind(pool, "remote")
	resolved, err := ResolveRemoteAgmsgPath(context.Background(), bound, "~/.agents/skills/agmsg")
	require.NoError(t, err)
	require.Equal(t, filepath.Join(home, ".agents", "skills", "agmsg"), resolved)
	present, err := RemoteAgmsgPresent(context.Background(), bound, resolved)
	require.NoError(t, err)
	require.True(t, present)
	ver, err := RemoteAgmsgVersion(context.Background(), bound, resolved)
	require.NoError(t, err)
	require.Equal(t, TestedAgmsgVersion, ver)
}

func TestLoginShellPathHandlesEmptyUnsetPathAndCshFallback(t *testing.T) {
	home, env := loginOnlyHost(t)
	loginBin := filepath.Join(home, "login-bin")

	// Empty and unset PATH must never produce a leading ":" (which puts "." on PATH)
	// or fail under set -eu.
	for _, tc := range []struct {
		name   string
		prefix string
		env    []string
	}{
		{"empty-path", "", []string{"HOME=" + home, "PATH=", "SHELL=/bin/sh"}},
		{"unset-path", "unset PATH\n", []string{"HOME=" + home, "SHELL=/bin/sh"}},
		{"csh-fallback", "", []string{"HOME=" + home, env[1], "SHELL=/bin/csh"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			//nolint:gosec // test shell
			cmd := exec.Command("/bin/sh", "-c", tc.prefix+"set -eu\n"+loginShellPath+`printf '%s' "$PATH"`)
			cmd.Env = tc.env
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, string(out))
			got := string(out)
			require.False(t, strings.HasPrefix(got, ":"), "must not add empty leading PATH entry: %q", got)
			require.Contains(t, got, loginBin)
		})
	}
}

func TestPrerequisitesAndInstallerOmitTrailingSeparatorWhenOutputIsEmpty(t *testing.T) {
	e := &toolExecution{probe: "", err: errors.New("exit status 9")}
	tool := NewTool(ToolOptions{Execution: e, Input: e, Archive: func(context.Context) ([]byte, error) {
		return []byte("archive"), nil
	}})
	err := hosttools.CheckPrerequisites(context.Background(), tool.Prerequisites("remote"))
	require.Error(t, err)
	require.False(t, strings.HasSuffix(err.Error(), ": "), err.Error())

	emptyOut := &emptyInputExecution{probe: probeMarker + "\nmissing\n", err: errors.New("exit status 9")}
	tool2 := NewTool(ToolOptions{Execution: emptyOut, Input: emptyOut, Archive: func(context.Context) ([]byte, error) {
		return []byte("archive"), nil
	}})
	_, err = tool2.Install(context.Background(), "remote")
	require.Error(t, err)
	require.False(t, strings.HasSuffix(err.Error(), "\n"), err.Error())
}

type emptyInputExecution struct {
	err   error
	probe string
}

func (e *emptyInputExecution) Run(context.Context, host.Host, string, ...string) ([]byte, error) {
	return []byte(e.probe), nil
}

func (e *emptyInputExecution) RunInput(context.Context, host.Host, string, io.Reader, ...string) ([]byte, error) {
	return nil, e.err
}
