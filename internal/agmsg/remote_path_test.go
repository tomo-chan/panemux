package agmsg

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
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
	profile := "PATH=\"$PATH:" + login + "\"; export PATH\n"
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
}
