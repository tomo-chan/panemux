package session

import (
	"context"
	"net"

	"golang.org/x/crypto/ssh"
)

// DialSSHClient is the narrow transport seam higher components use when they
// need a separate connection that must authenticate and retry exactly as a
// pane does. It returns the target connection and, for ProxyJump, the jump
// connection that must be closed after it.
func DialSSHClient(cfg SSHConfig, wrap func(net.Conn) net.Conn) (*ssh.Client, *ssh.Client, error) {
	return dialSSHClientUntil(cfg, nowFn().Add(dialRetryBudget), wrap)
}

// PingSSH reports whether an SSH transport still answers. It shares the pane
// keepalive semantics without exposing the session command-runner internals.
func PingSSH(ctx context.Context, client *ssh.Client) error {
	return pingSSH(ctx, client)
}
