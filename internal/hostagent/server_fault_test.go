package hostagent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"panemux/internal/app"
	domainagent "panemux/internal/domain/agent"
)

func taskObservation(t *testing.T, invalidClock bool) domainagent.Observation {
	t.Helper()
	now := time.Now()
	if invalidClock {
		now = time.Date(10001, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	return taskObservationAt(t, now, "sample")
}

func taskObservationAt(t *testing.T, now time.Time, sessionID string) domainagent.Observation {
	t.Helper()
	service := newObservationTestService(func(_ context.Context, script string) ([]byte, error) {
		output := string(syntheticCollection(script))
		output = strings.Replace(output, "::section claude/state\n", "::section claude/state\n::file 10.json\n"+
			`{"pid":10,"sessionId":"`+sessionID+`","cwd":"/workspace/demo","status":"working","startedAt":990000}`+
			"\n::file 11.json\n{\n", 1)
		output = strings.Replace(output, "::section ps\n", "::section ps\n10 1 claude\n11 1 claude\n", 1)
		return []byte(output), nil
	}, func() time.Time { return now })
	defer service.Close()
	return service.ReadLocalObservation(context.Background(), true)
}

func TestObservationMetadataAndInvalidClock(t *testing.T) {
	message := observationMessage(taskObservation(t, false), "remote")
	require.NotEmpty(t, message.Tasks)
	require.NotEmpty(t, message.Logs)
	require.NotEmpty(t, message.UnreadableNames)
	_, err := sendObservation(faultConn{Reader: strings.NewReader("")}, taskObservation(t, true), "remote", nil)
	require.ErrorContains(t, err, "encode observation")
}

type notifiedContext struct {
	context.Context
	called chan struct{}
}

func (c notifiedContext) Done() <-chan struct{} { close(c.called); return c.Context.Done() }

type secondWriteFailure struct {
	net.Conn
	writes int
}

func (c *secondWriteFailure) Write(p []byte) (int, error) {
	c.writes++
	if c.writes > 1 {
		return 0, io.ErrClosedPipe
	}
	return c.Conn.Write(p)
}

func TestRequestCancellationAndServerWriteFailures(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	called := make(chan struct{})
	readRequests(notifiedContext{Context: canceled, called: called},
		faultConn{Reader: strings.NewReader("{\"op\":\"ping\"}\n")})
	select {
	case <-called:
	case <-time.After(time.Second):
		t.Fatal("request admission ignored cancellation")
	}
	for _, op := range []string{opPing, opSubscribe, opWrite} {
		t.Run(op, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			observation := taskObservation(t, true)
			server := NewServer(ServerOptions{Collect: func(context.Context,
				bool) domainagent.Observation {
				return observation
			}})
			local, peer := net.Pipe()
			defer local.Close()
			defer peer.Close()
			done := make(chan struct{})
			go func() {
				defer close(done)
				server.serveClient(ctx, &secondWriteFailure{Conn: local}, func() {})
			}()
			var hello Message
			require.NoError(t, json.NewDecoder(peer).Decode(&hello))
			require.NoError(t, json.NewEncoder(peer).Encode(Request{Op: op, Full: true}))
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("failed writer kept serving")
			}
			cancel()
			server.collectors.Wait()
		})
	}
}

func TestSlowSubscriberKeepsOnlyNewestObservation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var calls atomic.Int32
	server := NewServer(ServerOptions{Interval: time.Millisecond, Collect: func(context.Context,
		bool) domainagent.Observation {
		calls.Add(1)
		return app.LocalObservation{}
	}})
	defer func() { cancel(); server.collectors.Wait() }()
	updates, unsubscribe := server.subscribe(ctx, false)
	require.Eventually(t, func() bool { return calls.Load() >= 3 }, time.Second, time.Millisecond)
	unsubscribe()
	cancel()
	server.collectors.Wait()
	require.Equal(t, 1, len(updates))
}

func TestNewSubscriberReceivesCachedObservationWithoutCollectingAgain(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	observation := taskObservation(t, false)
	var calls atomic.Int32
	server := NewServer(ServerOptions{Interval: time.Hour, Collect: func(context.Context, bool) domainagent.Observation {
		calls.Add(1)
		return observation
	}})
	defer func() { cancel(); server.collectors.Wait() }()
	first, unsubscribeFirst := server.subscribe(ctx, true)
	defer unsubscribeFirst()
	select {
	case <-first:
	case <-time.After(time.Second):
		t.Fatal("initial collection did not arrive")
	}
	second, unsubscribeSecond := server.subscribe(ctx, true)
	defer unsubscribeSecond()
	select {
	case cached := <-second:
		require.Equal(t, observationMessage(observation, "remote"), observationMessage(cached, "remote"))
	default:
		t.Fatal("new subscriber did not immediately receive the cached observation")
	}
	require.EqualValues(t, 1, calls.Load(), "cached delivery must not start another collection")
}

func TestServerWriteResultValidationAndHandlerFailures(t *testing.T) {
	write := validBoardWriteRequest()
	server := NewServer(ServerOptions{})
	missing := server.writeResult(context.Background(), Request{ID: 9})
	require.Equal(t, opWriteResult, missing.Op)
	require.Equal(t, uint64(9), missing.ID)
	require.Equal(t, "missing board write", missing.Error)

	unavailable := server.writeResult(context.Background(), Request{ID: 10, Write: &write})
	require.Equal(t, "board writes are unavailable", unavailable.Error)

	writeErr := errors.New("durable write failed")
	server = NewServer(ServerOptions{Write: func(context.Context, WriteRequest) error { return writeErr }})
	failed := server.writeResult(context.Background(), Request{ID: 11, Write: &write})
	require.Equal(t, writeErr.Error(), failed.Error)
}
