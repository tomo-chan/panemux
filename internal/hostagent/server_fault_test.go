package hostagent

import (
	"context"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"panemux/internal/app"
	domainagent "panemux/internal/domain/agent"
	"panemux/internal/hostagent/hostagentpb"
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
	snapshot := snapshotToProto(observationMessage(taskObservation(t, false), "remote"))
	require.NotEmpty(t, snapshot.GetTasks())
	require.NotEmpty(t, snapshot.GetHost().GetUnreadableStateFiles()[0].GetSourceName())
	_, err := snapshotState(snapshotToProto(observationMessage(taskObservation(t, true), "remote")))
	require.ErrorContains(t, err, "encode observation")
}

func TestSubscriptionValidationDuplicateAndUnknownPing(t *testing.T) {
	server := NewServer(ServerOptions{Collect: func(context.Context, bool) domainagent.Observation {
		return staticObservation{result: domainagent.HostResult{Status: domainagent.HostOK}}
	}})
	address, _ := serveGRPCTestServer(t, server)
	rpc := hostagentpb.NewHostAgentClient(grpcTestConn(t, address))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	missing, err := rpc.Subscribe(ctx, &hostagentpb.SubscribeRequest{Host: "remote"})
	require.NoError(t, err)
	_, err = missing.Recv()
	require.Equal(t, codes.InvalidArgument, status.Code(err))

	tooLong, err := rpc.Subscribe(ctx, &hostagentpb.SubscribeRequest{
		Host: strings.Repeat("a", 1025), SubscriptionId: "too-long"})
	require.NoError(t, err)
	_, err = tooLong.Recv()
	require.Equal(t, codes.InvalidArgument, status.Code(err))

	first, err := rpc.Subscribe(ctx, &hostagentpb.SubscribeRequest{Host: "remote", SubscriptionId: "duplicate"})
	require.NoError(t, err)
	_, err = first.Header()
	require.NoError(t, err)
	second, err := rpc.Subscribe(ctx, &hostagentpb.SubscribeRequest{Host: "remote", SubscriptionId: "duplicate"})
	require.NoError(t, err)
	_, err = second.Recv()
	require.Equal(t, codes.AlreadyExists, status.Code(err))

	_, err = rpc.Ping(ctx, &hostagentpb.PingRequest{Id: 1, SubscriptionId: "unknown"})
	require.Equal(t, codes.NotFound, status.Code(err))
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

type byteCountingListener struct {
	net.Listener
	written *atomic.Int64
}

func (l *byteCountingListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &byteCountingConn{Conn: conn, written: l.written}, nil
}

type byteCountingConn struct {
	net.Conn
	written *atomic.Int64
}

func (c *byteCountingConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.written.Add(int64(n))
	return n, err //nolint:wrapcheck // preserve the underlying connection write error
}

func TestServerShutdownForcesBlockedSubscriberSend(t *testing.T) {
	collected := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	observation := staticObservation{
		collectedAt: &collected,
		result:      domainagent.HostResult{Status: domainagent.HostOK, CollectedAt: &collected},
		tasks:       []domainagent.Task{{ID: "large", CWD: strings.Repeat("x", 2*1024*1024)}},
	}
	server := NewServer(ServerOptions{Interval: time.Hour, Collect: func(context.Context, bool) domainagent.Observation {
		return observation
	}})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	written := atomic.Int64{}
	counting := &byteCountingListener{Listener: listener, written: &written}
	serverCtx, cancelServer := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Serve(serverCtx, counting) }()

	conn := grpcTestConn(t, listener.Addr().String())
	rpc := hostagentpb.NewHostAgentClient(conn)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	subscription, err := rpc.Subscribe(ctx, &hostagentpb.SubscribeRequest{Host: "remote", SubscriptionId: "blocked"})
	require.NoError(t, err)
	_, err = subscription.Header()
	require.NoError(t, err)
	require.Eventually(t, func() bool { return written.Load() >= 64*1024 }, time.Second, time.Millisecond)
	time.Sleep(50 * time.Millisecond)

	cancelServer()
	timedOut := false
	select {
	case err = <-done:
		require.NoError(t, err)
	case <-time.After(1500 * time.Millisecond):
		timedOut = true
	}
	if timedOut {
		_ = conn.Close()
		select {
		case err = <-done:
			require.NoError(t, err)
		case <-time.After(2 * time.Second):
			t.Fatal("blocked agent server did not stop even after its client closed")
		}
	}
	require.False(t, timedOut, "agent server shutdown waited indefinitely for a subscriber that stopped reading")
}

func TestSubscriptionRejectsAnInvalidObservationClock(t *testing.T) {
	observation := taskObservation(t, true)
	server := NewServer(ServerOptions{Interval: time.Hour, Collect: func(context.Context, bool) domainagent.Observation {
		return observation
	}})
	address, _ := serveGRPCTestServer(t, server)
	rpc := hostagentpb.NewHostAgentClient(grpcTestConn(t, address))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	subscription, err := rpc.Subscribe(ctx, &hostagentpb.SubscribeRequest{Host: "remote", SubscriptionId: "invalid-clock"})
	require.NoError(t, err)
	_, err = subscription.Recv()
	require.ErrorContains(t, err, "encode observation")
}

type failingSubscribeServer struct {
	grpc.ServerStream
	headerErr error
	sendErr   error
}

func (s failingSubscribeServer) SendHeader(metadata.MD) error { return s.headerErr }
func (s failingSubscribeServer) Send(*hostagentpb.Snapshot) error {
	return s.sendErr
}
func (failingSubscribeServer) Context() context.Context { return context.Background() }

func TestSubscribeReportsHeaderFailure(t *testing.T) {
	service := &hostAgentService{server: NewServer(ServerOptions{}), ctx: context.Background()}
	err := service.Subscribe(
		&hostagentpb.SubscribeRequest{Host: "remote", SubscriptionId: "header-failure"},
		failingSubscribeServer{headerErr: io.ErrClosedPipe},
	)
	require.ErrorContains(t, err, "open observation subscription")
}

func TestSendSnapshotReportsWriteFailure(t *testing.T) {
	observation := staticObservation{result: domainagent.HostResult{Status: domainagent.HostOK}}
	_, sent, err := sendSnapshot(
		failingSubscribeServer{sendErr: io.ErrClosedPipe}, observation, "remote", nil, 1,
	)
	require.False(t, sent)
	require.ErrorContains(t, err, "write agent snapshot")
}
