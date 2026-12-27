package preview

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

type testSSHResponse struct {
	stdout string
	stderr string
	status uint32
}

// directTCPIPPayload is the channel-open payload an SSH client sends for a
// client-side ("-L" style) forward.
//
//nolint:govet // fieldalignment: the field order is the SSH wire format for direct-tcpip
type directTCPIPPayload struct {
	DestAddr string
	DestPort uint32
	SrcAddr  string
	SrcPort  uint32
}

// forwardRecorder captures the destinations a test SSH server was asked to
// connect to on the client's behalf.
type forwardRecorder struct {
	addrs []string
	ports []uint32
	mu    sync.Mutex
}

func (r *forwardRecorder) record(addr string, port uint32) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.addrs = append(r.addrs, addr)
	r.ports = append(r.ports, port)
}

func (r *forwardRecorder) snapshot() ([]string, []uint32) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.addrs...), append([]uint32(nil), r.ports...)
}

// startEchoServer runs a TCP echo server, standing in for a loopback service
// on the SSH host.
func startEchoServer(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				io.Copy(conn, conn) //nolint:errcheck // echo fixture ends when either side closes
			}()
		}
	}()
	return ln.Addr().String()
}

func pipeTestChannel(ch ssh.Channel, echoAddr string) {
	defer ch.Close()
	upstream, err := net.Dial("tcp", echoAddr)
	if err != nil {
		return
	}
	defer upstream.Close()
	done := make(chan struct{}, 2)
	go func() { io.Copy(upstream, ch); done <- struct{}{} }() //nolint:errcheck // echo fixture
	go func() { io.Copy(ch, upstream); done <- struct{}{} }() //nolint:errcheck // echo fixture
	<-done
}

func assertLoopbackRoundTrip(t *testing.T, conn net.Conn, payload string) {
	t.Helper()
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(conn, payload); err != nil {
		t.Fatalf("write: %v", err)
	}
	buf := make([]byte, len(payload))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(buf) != payload {
		t.Fatalf("round trip = %q, want %q", buf, payload)
	}
}

type testSSHTransport struct {
	handler     func(string) testSSHResponse
	addr        string
	hostKey     ssh.PublicKey
	forward     *forwardRecorder
	echoAddr    string
	connections []net.Conn
	commands    []string
	stdins      []string
	resizes     [][2]uint32
	mu          sync.Mutex
	sftp        bool
}

func startTestSSHTransport(
	t *testing.T,
	handler func(string) testSSHResponse,
	echoAddr string,
	forward *forwardRecorder,
) (*ssh.Client, *testSSHTransport) {
	t.Helper()
	transport := &testSSHTransport{handler: handler, echoAddr: echoAddr, forward: forward}
	serverCfg := &ssh.ServerConfig{NoClientAuth: true}
	signer := testSSHSigner(t)
	serverCfg.AddHostKey(signer)
	transport.hostKey = signer.PublicKey()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			raw, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			go transport.serve(raw, serverCfg)
		}
	}()

	transport.addr = listener.Addr().String()
	client, err := ssh.Dial("tcp", transport.addr, &ssh.ClientConfig{
		User:            "tester",
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), //nolint:gosec // ephemeral in-process test server
		Timeout:         5 * time.Second,
	})
	require.NoError(t, err)
	t.Cleanup(func() { client.Close() })
	return client, transport
}

func testSSHSigner(t *testing.T) ssh.Signer {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	signer, err := ssh.NewSignerFromKey(key)
	require.NoError(t, err)
	return signer
}

func (s *testSSHTransport) serve(raw net.Conn, cfg *ssh.ServerConfig) {
	conn, chans, reqs, err := ssh.NewServerConn(raw, cfg)
	if err != nil {
		raw.Close()
		return
	}
	defer conn.Close()
	s.mu.Lock()
	s.connections = append(s.connections, raw)
	s.mu.Unlock()
	go ssh.DiscardRequests(reqs)
	for newChannel := range chans {
		switch newChannel.ChannelType() {
		case "session":
			channel, requests, acceptErr := newChannel.Accept()
			if acceptErr != nil {
				continue
			}
			go s.serveSession(channel, requests)
		case "direct-tcpip":
			if s.forward == nil || s.echoAddr == "" {
				newChannel.Reject(ssh.Prohibited, "forwarding disabled")
				continue
			}
			var payload directTCPIPPayload
			if err := ssh.Unmarshal(newChannel.ExtraData(), &payload); err != nil {
				newChannel.Reject(ssh.ConnectionFailed, "bad payload")
				continue
			}
			s.forward.record(payload.DestAddr, payload.DestPort)
			channel, requests, acceptErr := newChannel.Accept()
			if acceptErr != nil {
				continue
			}
			go ssh.DiscardRequests(requests)
			go pipeTestChannel(channel, s.echoAddr)
		default:
			newChannel.Reject(ssh.UnknownChannelType, "unsupported")
		}
	}
}

func (s *testSSHTransport) serveSession(channel ssh.Channel, requests <-chan *ssh.Request) {
	for request := range requests {
		switch request.Type {
		case "pty-req":
			request.Reply(true, nil)
		case "window-change":
			s.recordResize(request)
		case "shell":
			request.Reply(true, nil)
			go func() { _, _ = io.Copy(channel, channel) }()
		case "subsystem":
			s.serveSubsystem(channel, request)
		case "exec":
			var payload struct{ Command string }
			_ = ssh.Unmarshal(request.Payload, &payload)
			s.mu.Lock()
			s.commands = append(s.commands, payload.Command)
			s.mu.Unlock()
			request.Reply(true, nil)
			if strings.HasPrefix(payload.Command, "tmux new-session ") ||
				strings.HasPrefix(payload.Command, "exec /bin/sh -c ") {

				go func() { _, _ = io.Copy(channel, channel) }()
				continue
			}
			if payload.Command == "sh -s" {
				script, _ := io.ReadAll(channel)
				s.mu.Lock()
				s.stdins = append(s.stdins, string(script))
				s.mu.Unlock()
			}
			response := testSSHResponse{}
			if s.handler != nil {
				response = s.handler(payload.Command)
			}
			_, _ = io.WriteString(channel, response.stdout)
			_, _ = io.WriteString(channel.Stderr(), response.stderr)
			_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{response.status}))
			_ = channel.Close()
		default:
			request.Reply(false, nil)
		}
	}
}

func (s *testSSHTransport) recordResize(request *ssh.Request) {
	var size struct{ Columns, Rows, Width, Height uint32 }
	_ = ssh.Unmarshal(request.Payload, &size)
	s.mu.Lock()
	s.resizes = append(s.resizes, [2]uint32{size.Columns, size.Rows})
	s.mu.Unlock()
}

// serveSubsystem serves the sftp subsystem, when the transport does, from
// this machine's filesystem, as a host's sftp-server serves its own.
func (s *testSSHTransport) serveSubsystem(channel ssh.Channel, request *ssh.Request) {
	var payload struct{ Name string }
	_ = ssh.Unmarshal(request.Payload, &payload)
	s.mu.Lock()
	serveSFTP := s.sftp
	s.mu.Unlock()
	if payload.Name != "sftp" || !serveSFTP {
		request.Reply(false, nil)
		return
	}
	request.Reply(true, nil)
	go func() {
		defer channel.Close()
		if server, err := sftp.NewServer(channel); err == nil {
			_ = server.Serve()
		}
	}()
}

func (s *testSSHTransport) dialClient(t *testing.T) *ssh.Client {
	t.Helper()
	client, err := ssh.Dial("tcp", s.addr, &ssh.ClientConfig{
		User:            "tester",
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), //nolint:gosec // ephemeral in-process test server
		Timeout:         5 * time.Second,
	})
	require.NoError(t, err)
	return client
}

func (s *testSSHTransport) closeConnections() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, conn := range s.connections {
		_ = conn.Close()
	}
}
