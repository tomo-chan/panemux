package session

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The preview reaches a pane's host with the connection the pane itself
// was dialed with (issue #387): an ssh_connections entry edited afterwards
// does not move it. Only where the shell starts is left out — it is the
// pane's, not the host's.
func TestSSHSessionsKeepTheConnectionTheyWereDialedWith(t *testing.T) {
	withBrowserShimEnabled(t, false)
	jump := &SSHConfig{Host: "jump.example.invalid", User: "demo"}
	cfg := SSHConfig{
		Host: "devbox.example.invalid", Port: 2222, User: "demo", KeyFile: "/workspace/user/.ssh/id",
		KnownHostsFile: "/workspace/user/.ssh/known_hosts", ConnectionName: "devbox", JumpHost: jump,
		Cwd: "/remote/home/demo/project", Shell: "/bin/zsh",
	}
	want := cfg
	want.Cwd, want.Shell = "", ""

	client, _ := startSessionTestSSHServer(t, nil)
	sess, err := newSSHSessionFromClient("pane-ssh", "SSH", cfg, client, nil)
	require.NoError(t, err)
	defer sess.Close()
	assert.Equal(t, want, sess.PreviewSSHConfig())

	client, _ = startSessionTestSSHServer(t, nil)
	tmux, err := newTmuxSSHSessionFromClient("pane-tmux", "tmux", "work", cfg, client, nil)
	require.NoError(t, err)
	defer tmux.Close()
	assert.Equal(t, want, tmux.PreviewSSHConfig())

	var _ PreviewTarget = sess
	var _ PreviewTarget = tmux
}
