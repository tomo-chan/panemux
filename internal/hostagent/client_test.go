package hostagent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"panemux/internal/board"
	domainagent "panemux/internal/domain/agent"
	"panemux/internal/host"
)

func TestClientDetectsRPCStallAndProtocolMismatch(t *testing.T) {
	for _, test := range []struct {
		want     error
		name     string
		protocol int
	}{
		{name: "mismatch", protocol: Protocol + 1, want: ErrProtocol},
		{name: "stalled", protocol: Protocol, want: context.DeadlineExceeded},
	} {
		t.Run(test.name, func(t *testing.T) {
			client, server := net.Pipe()
			defer server.Close()
			go func() {
				_ = json.NewEncoder(server).Encode(Message{Op: "hello", Protocol: test.protocol})
				var req Request
				_ = json.NewDecoder(server).Decode(&req)
			}()
			stream, err := newStream(context.Background(), client, "remote", false)
			if test.protocol != Protocol {
				require.ErrorIs(t, err, test.want)
				return
			}
			require.NoError(t, err)
			defer stream.close()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
			defer cancel()
			_, err = stream.observe(ctx)
			require.ErrorIs(t, err, test.want)
		})
	}
}

func TestClientPreservesMetadataAndReusesThenInvalidatesConnection(t *testing.T) {
	starts := 0
	tool := NewTool(inputFunc(func(context.Context, host.Host, string, io.Reader, ...string) ([]byte, error) {
		starts++
		return []byte("::panemux-agent\n{\"socket\":\"/runtime/demo/agent.sock\"}\n"), nil
	}), Source{})
	client := NewClient(tool, func(context.Context, host.Host, string) (net.Conn, error) {
		local, remote := net.Pipe()
		go serveSyntheticObservation(remote)
		return local, nil
	})
	defer client.Close()
	for range 2 {
		result, list, err := client.Observe(context.Background(), "remote", false)
		require.NoError(t, err)
		require.Equal(t, "remote", result.Name)
		require.Equal(t, "state-source", result.UnreadableStateFiles[0].SourceName)
		require.Len(t, list, 1)
		require.EqualValues(t, 99, list[0].Log.Size)
		require.WithinDuration(t, time.Now().Add(-time.Minute), *list[0].StartedAt, time.Second)
	}
	require.Equal(t, 1, starts)
	client.Forget("remote")
	_, _, err := client.Observe(context.Background(), "remote", false)
	require.NoError(t, err)
	require.Equal(t, 2, starts)
	client.Invalidate("remote")
	client.Close()
	_, _, err = client.Observe(context.Background(), "remote", false)
	require.Error(t, err)
}

func serveSyntheticObservation(conn net.Conn) {
	defer conn.Close()
	enc, dec := json.NewEncoder(conn), json.NewDecoder(conn)
	serverTime := time.Now().Add(-time.Hour)
	_ = enc.Encode(Message{Op: opHello, Protocol: Protocol, ServerTime: &serverTime})
	var req Request
	if dec.Decode(&req) != nil {
		return
	}
	at := time.Now().Add(-time.Hour)
	started := at.Add(-time.Minute)
	_ = enc.Encode(Message{Op: "snapshot", Protocol: Protocol, Host: domainagent.HostResult{Name: req.Host,
		Status: domainagent.HostOK, CollectedAt: &at,
		UnreadableStateFiles: []domainagent.UnreadableStateFile{{File: "state.json"}},
	},
		UnreadableNames: []string{"state-source"},
		Tasks:           []domainagent.Task{{StartedAt: &started}}, Logs: []*domainagent.LogVersion{{Size: 99}}})
	for dec.Decode(&req) == nil {
		if req.Op == opPing {
			_ = enc.Encode(Message{Op: "pong", Protocol: Protocol, ID: req.ID})
		}
	}
}

func TestClientFallsBackWithoutRepeatedStart(t *testing.T) {
	calls := 0
	tool := NewTool(inputFunc(func(context.Context, host.Host, string, io.Reader, ...string) ([]byte, error) {
		calls++
		return nil, errors.New("not installed")
	}), Source{})
	client := NewClient(tool, nil)
	defer client.Close()
	for range 2 {
		_, _, err := client.Observe(context.Background(), "remote", false)
		require.Error(t, err)
	}
	require.Equal(t, 1, calls)
}

func TestClientWriteRoundTrip(t *testing.T) {
	requests := make(chan Request, 1)
	client := NewClient(fixedStartTool(), func(context.Context, host.Host, string) (net.Conn, error) {
		local, remote := net.Pipe()
		go func() {
			defer remote.Close()
			enc, dec := json.NewEncoder(remote), json.NewDecoder(remote)
			_ = enc.Encode(Message{Op: opHello, Protocol: Protocol})
			var req Request
			if dec.Decode(&req) == nil {
				requests <- req
				_ = enc.Encode(Message{Op: opWriteResult, Protocol: Protocol, ID: req.ID})
			}
		}()
		return local, nil
	})
	defer client.Close()

	write := validBoardWriteRequest()
	require.NoError(t, client.Write(context.Background(), "remote", write))
	select {
	case req := <-requests:
		require.Equal(t, opWrite, req.Op)
		require.NotZero(t, req.ID)
		require.NotNil(t, req.Write)
		require.Equal(t, write, *req.Write)
	case <-time.After(time.Second):
		t.Fatal("write request did not reach the agent")
	}
}

func TestClientWriteErrorKindsStayDistinguishable(t *testing.T) {
	t.Run("missing agent", func(t *testing.T) {
		tool := NewTool(inputFunc(func(context.Context, host.Host, string, io.Reader, ...string) ([]byte, error) {
			return []byte("::panemux-agent\n{\"missing\":true}"), nil
		}), Source{})
		client := NewClient(tool, func(context.Context, host.Host, string) (net.Conn, error) {
			t.Fatal("a missing agent must not be dialed")
			return nil, nil
		})
		defer client.Close()
		require.ErrorIs(t, client.Write(context.Background(), "remote", validBoardWriteRequest()), ErrMissing)
	})

	t.Run("dial failure is not missing", func(t *testing.T) {
		client := NewClient(fixedStartTool(), func(context.Context, host.Host, string) (net.Conn, error) {
			return nil, io.ErrClosedPipe
		})
		defer client.Close()
		err := client.Write(context.Background(), "remote", validBoardWriteRequest())
		require.ErrorIs(t, err, io.ErrClosedPipe)
		require.NotErrorIs(t, err, ErrMissing)
	})

	t.Run("protocol mismatch", func(t *testing.T) {
		client := NewClient(fixedStartTool(), func(context.Context, host.Host, string) (net.Conn, error) {
			local, remote := net.Pipe()
			go func() {
				defer remote.Close()
				_ = json.NewEncoder(remote).Encode(Message{Op: opHello, Protocol: Protocol + 1})
			}()
			return local, nil
		})
		defer client.Close()
		require.ErrorIs(t, client.Write(context.Background(), "remote", validBoardWriteRequest()), ErrProtocol)
	})
}

func TestClientWriteValidatesBeforeDialing(t *testing.T) {
	called := false
	client := NewClient(fixedStartTool(), func(context.Context, host.Host, string) (net.Conn, error) {
		called = true
		return nil, io.ErrClosedPipe
	})
	defer client.Close()
	write := validBoardWriteRequest()
	write.Body = "bad\x00body"
	require.ErrorIs(t, client.Write(context.Background(), "remote", write), board.ErrUnsupportedMessage)
	require.False(t, called, "invalid input must be rejected before opening an agent channel")
}

func TestClientWriteSurfacesAgentError(t *testing.T) {
	client := NewClient(fixedStartTool(), func(context.Context, host.Host, string) (net.Conn, error) {
		local, remote := net.Pipe()
		go func() {
			defer remote.Close()
			enc, dec := json.NewEncoder(remote), json.NewDecoder(remote)
			_ = enc.Encode(Message{Op: opHello, Protocol: Protocol})
			var req Request
			if dec.Decode(&req) == nil {
				_ = enc.Encode(Message{Op: opWriteResult, Protocol: Protocol, ID: req.ID, Error: "write failed"})
			}
		}()
		return local, nil
	})
	defer client.Close()
	err := client.Write(context.Background(), "remote", validBoardWriteRequest())
	require.ErrorContains(t, err, "write failed")
}
