package session

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

func unixCommandConn(t *testing.T, accept, stall bool) *CommandConn {
	t.Helper()
	signer := testSSHSigner(t)
	config := &ssh.ServerConfig{NoClientAuth: true}
	config.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		raw, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		defer raw.Close()
		server, channels, requests, handshakeErr := ssh.NewServerConn(raw, config)
		if handshakeErr != nil {
			return
		}
		defer server.Close()
		go ssh.DiscardRequests(requests)
		for incoming := range channels {
			var payload struct {
				Path string
				Rest []byte `ssh:"rest"`
			}
			if !accept || incoming.ChannelType() != "direct-streamlocal@openssh.com" ||
				ssh.Unmarshal(incoming.ExtraData(), &payload) != nil || payload.Path != "/runtime/demo/agent.sock" {

				_ = incoming.Reject(ssh.Prohibited, "streamlocal disabled")
				continue
			}
			if stall {
				continue
			}
			channel, requests, channelErr := incoming.Accept()
			if channelErr != nil {
				continue
			}
			go ssh.DiscardRequests(requests)
			go func() { defer channel.Close(); _, _ = io.Copy(channel, channel) }()
		}
	}()
	client, err := ssh.Dial("tcp", listener.Addr().String(), &ssh.ClientConfig{
		User: "demo", HostKeyCallback: ssh.FixedHostKey(signer.PublicKey()), Timeout: time.Second,
	})
	require.NoError(t, err)
	conn := newCommandConn(client, nil)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func TestCommandConnDialUnixUsesStreamlocalAndReportsRefusal(t *testing.T) {
	for _, allowed := range []bool{true, false} {
		t.Run(map[bool]string{true: "allowed", false: "refused"}[allowed], func(t *testing.T) {
			conn := unixCommandConn(t, allowed, false)
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			stream, err := conn.DialUnix(ctx, "/runtime/demo/agent.sock")
			if !allowed {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			defer stream.Close()
			_, err = io.WriteString(stream, "ping")
			require.NoError(t, err)
			data := make([]byte, 4)
			_, err = io.ReadFull(stream, data)
			require.NoError(t, err)
			require.Equal(t, "ping", string(data))
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := unixCommandConn(t, true, false).DialUnix(ctx, "/runtime/demo/agent.sock")
	require.ErrorIs(t, err, context.Canceled)
}

func TestCommandConnDialUnixTimeoutRetiresPendingChannel(t *testing.T) {
	conn := unixCommandConn(t, true, true)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err := conn.DialUnix(ctx, "/runtime/demo/agent.sock")
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Eventually(t, func() bool { return conn.keepaliveCtx.Err() != nil }, time.Second, time.Millisecond)
}
