package hostagent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"panemux/internal/app"
	domainagent "panemux/internal/domain/agent"
)

func TestStreamReadPreservesTransportFailureAndSnapshotFailure(t *testing.T) {
	failure := errors.New("read interrupted")
	_, err := scanMessage(bufio.NewScanner(io.MultiReader(strings.NewReader(""), errorReader{err: failure})))
	require.ErrorIs(t, err, failure)
	s := &stream{err: failure, latest: &Message{Host: domainagent.HostResult{Status: domainagent.HostOK}}}
	_, err = s.snapshot(context.Background())
	require.ErrorIs(t, err, failure, "a cached success must not hide a broken stream")
}

type errorReader struct{ err error }

func (r errorReader) Read([]byte) (int, error) { return 0, r.err }

func TestPingIDsIncreaseAcrossRequests(t *testing.T) {
	local, peer := net.Pipe()
	defer peer.Close()
	s := &stream{conn: local, changed: make(chan struct{})}
	go s.read(bufio.NewScanner(local))
	defer s.close()
	ids := make(chan uint64, 2)
	go func() {
		dec, enc := json.NewDecoder(peer), json.NewEncoder(peer)
		for range 2 {
			var req Request
			if dec.Decode(&req) != nil {
				return
			}
			ids <- req.ID
			_ = enc.Encode(Message{Op: opPong, Protocol: Protocol, ID: req.ID})
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	require.NoError(t, s.ping(ctx))
	require.NoError(t, s.ping(ctx))
	require.EqualValues(t, 1, <-ids)
	require.EqualValues(t, 2, <-ids)
}

func TestExtraInternalMetadataDoesNotIndexPastPublicArrays(t *testing.T) {
	client := NewClient(fixedStartTool(), nil)
	defer client.Close()
	lane, err := client.lane(clientKey{host: "remote", endpoint: "test-endpoint"})
	require.NoError(t, err)
	lane.stream = &stream{conn: faultConn{Reader: strings.NewReader("")}, changed: make(chan struct{}), pong: 1,
		latest: &Message{Host: domainagent.HostResult{Status: domainagent.HostOK}, UnreadableNames: []string{"orphan"},
			Tasks: []domainagent.Task{{ID: "one"}, {ID: "two"}},
			Logs:  []*domainagent.LogVersion{{Size: 9}}}}
	result, list, err := client.Observe(context.Background(), "remote", false)
	require.NoError(t, err)
	require.Empty(t, result.UnreadableStateFiles)
	require.EqualValues(t, 9, list[0].Log.Size)
	require.Nil(t, list[1].Log)
}

func TestIdleClientBoundaryRetainsActiveAndBusyLanes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := NewClient(fixedStartTool(), nil)
		defer client.Close()
		closed := make(chan struct{})
		lane, err := client.lane(clientKey{host: "idle", endpoint: "test-endpoint"})
		require.NoError(t, err)
		lane.stream = &stream{conn: trackedCloseConn{closed: closed}}
		lane.usedAt = time.Now()
		busy, err := client.lane(clientKey{host: "busy", endpoint: "test-endpoint"})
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
	local, peer := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); server.serveClient(ctx, local, func() {}) }()
	defer func() { cancel(); peer.Close(); <-done; server.collectors.Wait() }()
	require.NoError(t, peer.SetDeadline(time.Now().Add(time.Second)))
	scanner := bufio.NewScanner(peer)
	_, err := scanMessage(scanner)
	require.NoError(t, err)
	require.NoError(t, json.NewEncoder(peer).Encode(Request{Op: opSubscribe, Host: strings.Repeat("a", 1024)}))
	snapshot, err := scanMessage(scanner)
	require.NoError(t, err)
	require.Equal(t, opSnapshot, snapshot.Op)
	require.Len(t, snapshot.Host.Name, 1024)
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
