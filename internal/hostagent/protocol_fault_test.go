package hostagent

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	domainagent "panemux/internal/domain/agent"
)

type faultConn struct {
	io.Reader
	writeErr error
}

func (c faultConn) Write(p []byte) (int, error) {
	if c.writeErr != nil {
		return 0, c.writeErr
	}
	return len(p), nil
}
func (faultConn) Close() error                     { return nil }
func (faultConn) LocalAddr() net.Addr              { return &net.UnixAddr{Net: "unix"} }
func (faultConn) RemoteAddr() net.Addr             { return &net.UnixAddr{Net: "unix"} }
func (faultConn) SetDeadline(time.Time) error      { return nil }
func (faultConn) SetReadDeadline(time.Time) error  { return nil }
func (faultConn) SetWriteDeadline(time.Time) error { return nil }

func TestStopProtocolFailuresAndReadinessCancellation(t *testing.T) {
	path := isolatedRuntime(t)
	staleSocket(t, path)
	for _, test := range []struct {
		writeErr    error
		name, input string
	}{
		{name: "greeting", input: ""},
		{name: "write", input: "{}\n", writeErr: io.ErrClosedPipe},
		{name: "missing ack", input: "{}\n"},
		{name: "wrong ack", input: "{}\n{}\n"},
		{name: "malformed ack", input: "{}\n!\n"},
		{name: "socket retained", input: "{}\n{\"op\":\"stopped\"}\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
			defer cancel()
			require.Error(t, stopConnection(ctx, faultConn{Reader: strings.NewReader(test.input),
				writeErr: test.writeErr}, path))
		})
	}
	require.ErrorContains(t, stopConnection(context.Background(), faultConn{Reader: strings.NewReader("")},
		path), "greeting")
	file, err := privateFile(path + ".log")
	require.NoError(t, err)
	defer file.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = waitForStart(ctx, path, file, make(chan error))
	require.ErrorIs(t, err, context.Canceled)
}

func TestAgentMalformedMessagesAndTransportErrors(t *testing.T) {
	for _, input := range []string{"!\n", strings.Repeat("x", maxMessage+1)} {
		_, err := scanMessage(bufio.NewScanner(strings.NewReader(input)))
		require.Error(t, err)
	}
	_, err := newStream(context.Background(),
		faultConn{Reader: strings.NewReader("{\"protocol\":2,\"op\":\"wrong\"}\n")}, "", false)
	require.ErrorContains(t, err, "greeting")
	conn := faultConn{Reader: strings.NewReader(""), writeErr: io.ErrClosedPipe}
	channel := &stream{conn: conn, changed: make(chan struct{})}
	_, err = channel.observe(context.Background())
	require.ErrorIs(t, err, io.ErrClosedPipe)
	require.ErrorIs(t, writeMessage(conn, Message{}), io.ErrClosedPipe)
	for _, test := range []struct{ name, input string }{
		{"unexpected", "{\"protocol\":2,\"op\":\"invalid\"}\n"},
		{"disconnected", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := &stream{conn: faultConn{Reader: strings.NewReader(test.input)}, changed: make(chan struct{})}
			s.read(bufio.NewScanner(strings.NewReader(test.input)))
			require.Error(t, s.ping(context.Background()))
			_, err := s.snapshot(context.Background())
			require.Error(t, err)
		})
	}
	message := Message{}
	adjustObservationClock(&message, time.Hour)
	require.Nil(t, message.Host.CollectedAt)
}

func TestServerRejectsInvalidRequestsAndJoinsFailedConnections(t *testing.T) {
	service := tasks.New(tasks.Options{RunLocal: func(context.Context, string) ([]byte, error) {
		return nil,
			errors.New("unavailable")
	}})
	defer service.Close()
	server := NewServer(ServerOptions{Collect: service.ReadLocalObservation})
	for _, input := range []string{"!\n", "{\"op\":\"invalid\"}\n", `{"op":"subscribe","host":"` +
		strings.Repeat("a", 1025) + `"}` + "\n",
		"{\"op\":\"subscribe\"}\n{\"op\":\"subscribe\"}\n"} {
		server.serveClient(context.Background(), faultConn{Reader: strings.NewReader(input)}, func() {})
	}
	server.serveClient(context.Background(), faultConn{Reader: strings.NewReader(""),
		writeErr: io.ErrClosedPipe}, func() {})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	require.NoError(t, listener.Close())
	require.Error(t, server.Serve(context.Background(), listener))
}

func TestServerObservationMetadataAndEncodeErrors(t *testing.T) {
	_, err := sendObservation(faultConn{Reader: strings.NewReader("")}, domainagent.Observation{}, "", nil)
	require.NoError(t, err)
	file, err := os.CreateTemp(t.TempDir(), "log-*")
	require.NoError(t, err)
	require.NoError(t, file.Close())
	_, err = waitForStart(context.Background(), "relative", file, closedExit())
	require.Error(t, err)
}

func closedExit() <-chan error {
	ch := make(chan error, 1)
	ch <- errors.New("child failed")
	return ch
}
