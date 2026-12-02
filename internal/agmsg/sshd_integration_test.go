package agmsg

import (
	"context"
	"net"
	"os"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
	"panemux/internal/host"
	"panemux/internal/hostexec"
	"panemux/internal/hosttools"
	"panemux/internal/session"
)

// sshdPoolFromEnv dials the container `make test-sshd` starts
// (scripts/test-sshd.sh). Without it the test is skipped.
func sshdPoolFromEnv(t *testing.T) *hostexec.Pool {
	t.Helper()
	addr := os.Getenv("PANEMUX_SSHD_ADDR")
	if addr == "" {
		t.Skip("needs the sshd container that `make test-sshd` starts")
	}
	name, portText, err := net.SplitHostPort(addr)
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)
	cfg := session.SSHConfig{
		Host: name, Port: port, User: os.Getenv("PANEMUX_SSHD_USER"),
		KeyFile: os.Getenv("PANEMUX_SSHD_KEY"), KnownHostsFile: os.Getenv("PANEMUX_SSHD_KNOWN_HOSTS"),
	}
	pool := hostexec.New(hostexec.Options{
		Hosts: func() []string { return []string{"remote"} },
		Dial: func(string) (hostexec.Conn, error) {
			return session.DialCommandConn(cfg) //nolint:wrapcheck // test dialer
		},
	})
	t.Cleanup(pool.Close)
	return pool
}

// A real sshd runs each request through a non-login bash whose ~/.bashrc
// prints first, under dash as /bin/sh, with node only on the login PATH.
func TestSSHDInstallsAndUpdatesAgmsgOverARealExecChannel(t *testing.T) {
	pool := sshdPoolFromEnv(t)
	ctx := context.Background()
	archive := installerFixture(t, loginNodeInstaller)
	tool := NewTool(ToolOptions{Execution: pool, Input: pool,
		Archive: func(context.Context) ([]byte, error) { return archive, nil }})

	out, err := pool.Run(ctx, "remote", `rm -rf "$HOME/.agents"; command -v node || echo no-node`)
	require.NoError(t, err)
	require.Contains(t, string(out), "rc banner", "Debian's ~/.bashrc must emit its banner before the command")
	require.Contains(t, string(out), "no-node", "the exec channel's PATH must lack node")

	require.NoError(t, hosttools.CheckPrerequisites(ctx, tool.Prerequisites("remote")))
	require.Equal(t, hosttools.Missing, tool.Check(ctx, "remote").Status)
	state, err := tool.Install(ctx, "remote")
	require.NoError(t, err)
	require.Equal(t, hosttools.Installed, state.Status)

	_, err = pool.Run(ctx, "remote", `printf '1.0.0\n' > "$HOME/.agents/skills/agmsg/VERSION"`)
	require.NoError(t, err)
	state, err = tool.Update(ctx, "remote")
	require.NoError(t, err)
	require.Equal(t, hosttools.Installed, state.Status)
	require.Equal(t, TestedAgmsgVersion, state.Version)

	bound := host.Bind(pool, "remote")
	resolvedPath, err := ResolveRemoteAgmsgPath(ctx, bound, "~/.agents/skills/agmsg")
	require.NoError(t, err, "remote $HOME probe must ignore ~/.bashrc banners")
	require.Equal(t, "/home/agent/.agents/skills/agmsg", resolvedPath)
	present, err := RemoteAgmsgPresent(ctx, bound, resolvedPath)
	require.NoError(t, err)
	require.True(t, present, "presence probe must ignore ~/.bashrc banners")
	ver, err := RemoteAgmsgVersion(ctx, bound, resolvedPath)
	require.NoError(t, err)
	require.Equal(t, TestedAgmsgVersion, ver, "version probe must ignore ~/.bashrc banners")

	client := NewRemoteAgmsgClient("remote", resolvedPath, bound)
	_, err = client.Since(ctx, "team", "", 10)
	require.NoError(t, err, "the relay finds node through the login PATH")
}

func TestSSHDReportsStderrOfAFailedCommand(t *testing.T) {
	pool := sshdPoolFromEnv(t)
	_, err := pool.Run(context.Background(), "remote", "echo 'diagnostic on stderr' >&2; exit 3")
	require.ErrorContains(t, err, "diagnostic on stderr")
	require.ErrorContains(t, err, "status 3")
}
