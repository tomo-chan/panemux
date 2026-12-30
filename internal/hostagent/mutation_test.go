package hostagent

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"
	"panemux/internal/app"
	domainagent "panemux/internal/domain/agent"
	"panemux/internal/hostagent/hostagentpb"
)

func TestStreamReadPreservesTransportFailureAndSnapshotFailure(t *testing.T) {
	failure := errors.New("read interrupted")
	s := &stream{err: failure, latest: &Message{Host: domainagent.HostResult{Status: domainagent.HostOK}}}
	_, err := s.snapshot(context.Background())
	require.ErrorIs(t, err, failure, "a cached success must not hide a broken stream")

	invalid := snapshotToProto(Message{Host: domainagent.HostResult{CollectedAt: ptrTo(time.Now())}})
	invalid.Host.CollectedAt.Seconds = -62135596801
	received := false
	broken := unitStream(unitHostConnection(t, hostAgentClientHandlers{}))
	broken.rpcStream = testSubscribeClient{recv: func() (*hostagentpb.Snapshot, error) {
		if received {
			return nil, failure
		}
		received = true
		return invalid, nil
	}}
	broken.read()
	_, err = broken.snapshot(context.Background())
	require.ErrorContains(t, err, "decode agent")
}

func TestPingIDsIncreaseAcrossRequests(t *testing.T) {
	ids := make(chan uint64, 2)
	rpc := hostAgentClientHandlers{ping: func(_ context.Context, req *hostagentpb.PingRequest,
		_ ...grpc.CallOption) (*hostagentpb.Pong, error) {
		ids <- req.GetId()
		return &hostagentpb.Pong{Id: req.GetId(), ObservedAt: timestamppb.Now()}, nil
	}}
	s := unitStream(unitHostConnection(t, rpc))
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	require.NoError(t, s.ping(ctx))
	require.NoError(t, s.ping(ctx))
	require.EqualValues(t, 1, <-ids)
	require.EqualValues(t, 2, <-ids)
}

func TestIdleClientBoundaryRetainsActiveAndBusyLanes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := NewClient(fixedStartTool(), nil)
		defer client.Close()
		conn, closed := closingUnitHostConnection(t, hostAgentClientHandlers{})
		lane, err := client.lane(clientKey{host: "idle"})
		require.NoError(t, err)
		lane.stream = unitStream(conn)
		lane.usedAt = time.Now()
		busy, err := client.lane(clientKey{host: "busy"})
		require.NoError(t, err)
		busy.mu.Lock()
		defer busy.mu.Unlock()
		synctest.Wait()
		time.Sleep(20 * time.Second)
		synctest.Wait()
		select {
		case <-closed:
			t.Fatal("stream expired at the inclusive twenty-second boundary")
		default:
		}
		time.Sleep(5 * time.Second)
		synctest.Wait()
		select {
		case <-closed:
		default:
			t.Fatal("idle stream was not closed on the next sweep")
		}
	})
}

type waitingListener struct {
	closed chan struct{}
	once   sync.Once
}

func (l *waitingListener) Accept() (net.Conn, error) { <-l.closed; return nil, net.ErrClosed }
func (l *waitingListener) Close() error              { l.once.Do(func() { close(l.closed) }); return nil }
func (*waitingListener) Addr() net.Addr              { return &net.UnixAddr{Net: "unix"} }

func TestDefaultServerIdleBoundary(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		listener := &waitingListener{closed: make(chan struct{})}
		defer listener.Close()
		server := NewServer(ServerOptions{})
		done := make(chan error, 1)
		go func() { done <- server.Serve(context.Background(), listener) }()
		synctest.Wait()
		time.Sleep(5*time.Minute - time.Second)
		synctest.Wait()
		select {
		case <-listener.closed:
			t.Fatal("server exited before five idle minutes")
		default:
		}
		time.Sleep(time.Second)
		synctest.Wait()
		select {
		case <-listener.closed:
			require.NoError(t, <-done)
		default:
			t.Fatal("server stayed alive beyond its idle deadline")
		}
	})
}

func TestMaximumHostAliasIsAccepted(t *testing.T) {
	observation := app.LocalObservation{}
	server := NewServer(ServerOptions{Collect: func(context.Context, bool) domainagent.Observation { return observation }})
	address, _ := serveGRPCTestServer(t, server)
	rpc := hostagentpb.NewHostAgentClient(grpcTestConn(t, address))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	subscription, err := rpc.Subscribe(ctx, &hostagentpb.SubscribeRequest{
		Host: strings.Repeat("a", 1024), SubscriptionId: "maximum-host"})
	require.NoError(t, err)
	snapshot, err := subscription.Recv()
	require.NoError(t, err)
	require.Len(t, snapshot.GetHost().GetName(), 1024)
}

func TestStaleSocketRemovalErrorIsPreserved(t *testing.T) {
	path := isolatedRuntime(t)
	staleSocket(t, path)
	failure := errors.New("cannot retire socket")
	system.remove = func(string) error { return failure }
	require.ErrorIs(t, ServeLocal(context.Background(), NewServer(ServerOptions{})), failure)
}

func TestZeroCollectionIntervalUsesFiveSeconds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server := NewServer(ServerOptions{Collect: func(context.Context, bool) domainagent.Observation {
			return app.LocalObservation{}
		}})
		require.Positive(t, server.opts.Interval)
		ctx, cancel := context.WithCancel(context.Background())
		updates, unsubscribe := server.subscribe(ctx, false)
		defer func() { cancel(); server.collectors.Wait() }()
		defer unsubscribe()
		<-updates
		time.Sleep(5*time.Second - time.Nanosecond)
		select {
		case <-updates:
			t.Fatal("collection repeated too early")
		default:
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		select {
		case <-updates:
		default:
			t.Fatal("default collection did not repeat after five seconds")
		}
	})
}

func TestSnapshotFreshnessHandlesMissingAndOlderTimestamps(t *testing.T) {
	old := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	recent := old.Add(time.Minute)
	for _, test := range []struct {
		collected, observed, want *time.Time
		name                      string
	}{
		{&old, nil, &old, "no pong"},
		{nil, &recent, &recent, "no timestamp"},
		{&recent, &old, &recent, "older pong"},
		{&old, &recent, &recent, "newer pong"},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := &stream{latest: &Message{Host: domainagent.HostResult{CollectedAt: test.collected}}, observedAt: test.observed}
			snapshot, err := s.snapshot(context.Background())
			require.NoError(t, err)
			require.Equal(t, test.want, snapshot.Host.CollectedAt)
		})
	}
}

func TestFinalUnsubscribeCancelsCollection(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	collecting, canceled := make(chan struct{}), make(chan struct{})
	server := NewServer(ServerOptions{Collect: func(ctx context.Context, _ bool) domainagent.Observation {
		close(collecting)
		<-ctx.Done()
		close(canceled)
		return app.LocalObservation{}
	}})
	defer func() { cancel(); server.collectors.Wait() }()
	_, unsubscribe := server.subscribe(ctx, false)
	select {
	case <-collecting:
	case <-time.After(time.Second):
		t.Fatal("collection did not start")
	}
	unsubscribe()
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("last unsubscribe did not cancel collection")
	}
}
