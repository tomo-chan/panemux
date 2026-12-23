package session

import (
	"context"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func sshdConfigFromEnv(t *testing.T) SSHConfig {
	t.Helper()
	addr := os.Getenv("PANEMUX_SSHD_ADDR")
	if addr == "" {
		t.Skip("needs the sshd container that `make test-sshd` starts")
	}
	host, portText, err := net.SplitHostPort(addr)
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)
	return SSHConfig{
		Host:           host,
		Port:           port,
		User:           os.Getenv("PANEMUX_SSHD_USER"),
		KeyFile:        os.Getenv("PANEMUX_SSHD_KEY"),
		KnownHostsFile: os.Getenv("PANEMUX_SSHD_KNOWN_HOSTS"),
	}
}

// The disposable sshd fixture's bashrc prints before every exec command. The
// framed probe has to synchronize after that ordinary output before its h/N/n
// evidence can be trusted. The lock and home here are synthetic container
// state, and the container itself is the cleanup for the files.
func TestSSHDRemoteWorkdirOpenHomeFilesIgnoresRCBanner(t *testing.T) {
	conn, err := DialCommandConn(sshdConfigFromEnv(t))
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	const lockName = "66666666-6666-4666-8666-666666666666.lock"
	start := `mkdir -p "$HOME/.gemini/antigravity-cli/presence"; ` +
		`: > "$HOME/.gemini/antigravity-cli/presence/` + lockName + `"; ` +
		`(exec 9<"$HOME/.gemini/antigravity-cli/presence/` + lockName + `"; exec sleep 20) </dev/null >/dev/null 2>&1 & ` +
		`pid=$!; printf '%s' "$pid"`
	out, err := conn.Run(ctx, start, nil)
	require.NoError(t, err)
	fields := strings.Fields(string(out))
	require.NotEmpty(t, fields)
	pid, err := strconv.Atoi(fields[len(fields)-1])
	require.NoError(t, err)
	defer func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, _ = conn.Run(cleanupCtx, "kill "+strconv.Itoa(pid)+" 2>/dev/null || true", nil)
		cleanupCancel()
	}()

	host := remoteWorkdirHost{
		logScope: "sshd-test",
		run:      commandConnRunner{ctx: ctx, conn: conn}.Output,
	}
	got, err := host.OpenHomeFiles(pid, ".gemini/antigravity-cli")

	require.NoError(t, err)
	assert.Contains(t, got, "presence/"+lockName)
}
