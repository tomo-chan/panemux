package main

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/agmsg"
	"panemux/internal/config"
	"panemux/internal/host"
	"panemux/internal/hostagent"
	"panemux/internal/relay"
)

func relayTestConfig() *config.Config {
	cfg := config.Default()
	cfg.Relay.Enabled = true
	cfg.Relay.Team = "panemux"
	cfg.SSHConnections = map[string]config.SSHConnection{}
	return cfg
}

func TestSetupRelayDisabledAndEnabledComposition(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	cfg := relayTestConfig()
	cfg.Relay.Enabled = false
	assert.Nil(t, setupRelay(cfg, nil, nil, nil, nil, nil))
	cfg.Relay.Enabled = true

	cfg.SSHConnections["dev"] = config.SSHConnection{Host: "dev.example"}
	service := setupRelay(cfg, nil, nil,
		func(context.Context, host.Host, relay.Write) error { return nil },
		func(context.Context, host.Host, string) ([]string, error) { return nil, nil },
		func(context.Context, host.Host, string, hostagent.RelayRowHandler) error { return nil },
	)
	require.NotNil(t, service)
	assert.Equal(t, "panemux", service.team)
	require.NotNil(t, service.router)
	require.NotNil(t, service.localPublisher)
	links := relayDestinationLinks(service.readConfig, nil, nil, serverLocalSink(), agmsg.LocalRelayTransport{})
	assert.Contains(t, links, "local")
	assert.Contains(t, links, "ssh:dev")
}

func TestRemoteDestinationLinkClassifiesPermanentAgentFailure(t *testing.T) {
	link := remoteDestinationLink{
		target: host.Host("dev"),
		write: func(context.Context, host.Host, relay.Write) error {
			return hostagent.ErrWriterUnavailable
		},
		roster: func(context.Context, host.Host, string) ([]string, error) {
			return nil, hostagent.ErrWriterUnavailable
		},
	}
	err := link.Write(context.Background(), relay.Write{})
	require.ErrorIs(t, err, relay.ErrDestinationUnavailable)
	_, err = link.Members(context.Background(), "panemux")
	require.ErrorIs(t, err, relay.ErrDestinationUnavailable)

	empty := remoteDestinationLink{target: host.Host("dev")}
	require.ErrorIs(t, empty.Write(context.Background(), relay.Write{}), relay.ErrDestinationUnavailable)
	_, err = empty.Members(context.Background(), "panemux")
	require.ErrorIs(t, err, relay.ErrDestinationUnavailable)
}

type relayWriteRecorder struct {
	members []string
	writes  []relay.Write
	mu      sync.Mutex
}

func (r *relayWriteRecorder) write(_ context.Context, _ host.Host, write relay.Write) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.writes = append(r.writes, write)
	return nil
}

func (r *relayWriteRecorder) roster(context.Context, host.Host, string) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.members...), nil
}

func (r *relayWriteRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.writes)
}

func (r *relayWriteRecorder) first() relay.Write {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.writes[0]
}

func TestRelayServiceRemoteStreamRoutesRowsIndependently(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	cfg := relayTestConfig()
	cfg.SSHConnections["dev"] = config.SSHConnection{Host: "dev.example"}
	cfg.SSHConnections["other"] = config.SSHConnection{Host: "other.example"}
	recorder := &relayWriteRecorder{members: []string{"bob"}}
	rowHandled := make(chan struct{})
	stream := func(ctx context.Context, target host.Host, _ string, handler hostagent.RelayRowHandler) error {
		if target == host.Host("dev") {
			select {
			case <-rowHandled:
			default:
				_, err := handler(ctx, relay.HistoryRow{
					At: time.Now(), ID: "row-1", Team: "panemux", From: "alice", To: "bob@ssh:other", Body: "payload",
				})
				require.NoError(t, err)
				close(rowHandled)
			}
		}
		<-ctx.Done()
		return ctx.Err()
	}
	service := setupRelay(cfg, nil, nil, recorder.write, recorder.roster, stream)
	require.NotNil(t, service)
	service.localPublisher = nil
	service.retryInterval = time.Hour
	service.scanInterval = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { service.Run(ctx); close(done) }()

	select {
	case <-rowHandled:
	case <-time.After(2 * time.Second):
		t.Fatal("remote relay row was not handled")
	}
	require.Eventually(t, func() bool { return recorder.count() == 1 }, time.Second, time.Millisecond)
	write := recorder.first()
	assert.Equal(t, relay.Source{Host: "ssh:dev", Team: "panemux", RowID: "row-1"}, write.Source)
	assert.Equal(t, "alice@ssh:dev", write.From)
	assert.Equal(t, "bob", write.To)
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("relay service did not stop")
	}
}

type mutableRelayConfig struct {
	cfg *config.Config
	mu  sync.Mutex
}

func (m *mutableRelayConfig) read(visit func(*config.Config)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	visit(m.cfg)
}

func (m *mutableRelayConfig) mutate(change func(*config.Config)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	change(m.cfg)
}

func TestRelayServiceAddsAndRemovesRemoteWorkersWithConfig(t *testing.T) {
	cfg := relayTestConfig()
	mutable := &mutableRelayConfig{cfg: cfg}
	started := make(chan host.Host, 4)
	canceled := make(chan host.Host, 4)
	stream := func(ctx context.Context, target host.Host, _ string, _ hostagent.RelayRowHandler) error {
		started <- target
		<-ctx.Done()
		canceled <- target
		return ctx.Err()
	}
	router, err := relay.NewRouter(relay.RouterConfig{
		Team: "panemux", Links: func() map[string]relay.DestinationLink { return nil },
	})
	require.NoError(t, err)
	service := &relayService{
		team: "panemux", router: router, readConfig: mutable.read, stream: stream,
		retryInterval: time.Hour, scanInterval: time.Millisecond,
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { service.Run(ctx); close(done) }()

	mutable.mutate(func(cfg *config.Config) { cfg.SSHConnections["dev"] = config.SSHConnection{Host: "dev.example"} })
	select {
	case target := <-started:
		assert.Equal(t, host.Host("dev"), target)
	case <-time.After(time.Second):
		t.Fatal("added ssh connection did not start a relay worker")
	}
	mutable.mutate(func(cfg *config.Config) { delete(cfg.SSHConnections, "dev") })
	select {
	case target := <-canceled:
		assert.Equal(t, host.Host("dev"), target)
	case <-time.After(time.Second):
		t.Fatal("removed ssh connection did not stop its relay worker")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("relay service did not stop")
	}
}

func TestClassifyRelayDestinationErrorLeavesTransientErrors(t *testing.T) {
	transient := errors.New("ssh unavailable")
	assert.Equal(t, transient, classifyRelayDestinationError(transient))
	assert.NoError(t, classifyRelayDestinationError(nil))
}

func TestRelayServiceStatusHandlesMissingRouter(t *testing.T) {
	var nilService *relayService
	assert.Empty(t, nilService.Status().ByDestination)
	assert.Empty(t, (&relayService{}).Status().ByDestination)
	router, err := relay.NewRouter(relay.RouterConfig{
		Team: "panemux", Links: func() map[string]relay.DestinationLink { return nil },
	})
	require.NoError(t, err)
	assert.Empty(t, (&relayService{router: router}).Status().ByDestination)
}

func TestSetupRelayUsesInjectedConfigReader(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	cfg := relayTestConfig()
	readerCfg := relayTestConfig()
	readerCfg.SSHConnections["reader"] = config.SSHConnection{Host: "reader.example"}
	reader := func(visit func(*config.Config)) { visit(readerCfg) }
	service := setupRelay(cfg, nil, nil,
		func(context.Context, host.Host, relay.Write) error { return nil },
		func(context.Context, host.Host, string) ([]string, error) { return nil, nil },
		func(context.Context, host.Host, string, hostagent.RelayRowHandler) error { return nil },
		reader,
	)
	require.NotNil(t, service)
	links := relayDestinationLinks(service.readConfig, nil, nil, serverLocalSink(), agmsg.LocalRelayTransport{})
	assert.Contains(t, links, "ssh:reader")
	assert.NotContains(t, links, "ssh:dev")
}

func TestSetupRelayCompositionFailures(t *testing.T) {
	t.Run("invalid team", func(t *testing.T) {
		t.Setenv("XDG_STATE_HOME", t.TempDir())
		cfg := relayTestConfig()
		cfg.Relay.Team = "bad/team"
		assert.Nil(t, setupRelay(cfg, nil, nil, nil, nil, nil))
	})
	t.Run("cursor path", func(t *testing.T) {
		t.Setenv("XDG_STATE_HOME", "relative-state")
		cfg := relayTestConfig()
		service := setupRelay(cfg, nil, nil, nil, nil, nil)
		require.NotNil(t, service)
		require.Error(t, service.localErr)
		assert.Nil(t, service.localPublisher)
	})
}

func TestServerLocalSinkConstructsLazily(t *testing.T) {
	t.Run("construction succeeds", func(t *testing.T) {
		t.Setenv("XDG_STATE_HOME", t.TempDir())
		err := serverLocalSink().Write(context.Background(), relay.Write{})
		require.ErrorIs(t, err, relay.ErrInvalidWrite)
	})
	t.Run("state path failure", func(t *testing.T) {
		t.Setenv("XDG_STATE_HOME", "relative-state")
		err := serverLocalSink().Write(context.Background(), relay.Write{})
		require.ErrorContains(t, err, "absolute")
	})
}

func TestLocalDestinationLinkDelegatesWriteAndRoster(t *testing.T) {
	constructionErr := errors.New("construction failed")
	sink := relay.NewLazySink(func() (*relay.Sink, error) { return nil, constructionErr })
	homeErr := errors.New("home unavailable")
	link := localDestinationLink{
		sink:      sink,
		transport: agmsg.LocalRelayTransport{Home: func() (string, error) { return "", homeErr }},
	}
	require.ErrorIs(t, link.Write(context.Background(), relay.Write{}), constructionErr)
	_, err := link.Members(context.Background(), "panemux")
	require.ErrorIs(t, err, homeErr)
}

type relayServiceTestOutbox struct {
	membersErr   error
	membersCalls chan struct{}
}

func (o *relayServiceTestOutbox) Members(context.Context, string) ([]string, error) {
	if o.membersCalls != nil {
		o.membersCalls <- struct{}{}
	}
	return nil, o.membersErr
}

func (o *relayServiceTestOutbox) Messages(context.Context, string, string, int) ([]relay.HistoryRow, error) {
	return nil, nil
}

func (o *relayServiceTestOutbox) Send(context.Context, string, string, string, string) error {
	return nil
}

type relayServiceCursorStore struct {
	present bool
}

func (s relayServiceCursorStore) Load() (relay.CursorSnapshot, bool, error) {
	return relay.CursorSnapshot{Team: "panemux", EmptyHistory: true}, s.present, nil
}

func (s relayServiceCursorStore) Save(relay.CursorSnapshot) error { return nil }

type relayServiceTransport struct{}

func (relayServiceTransport) Deliver(_ context.Context, row relay.OutgoingRow) (relay.Ack, error) {
	return relay.Ack{Seq: row.Seq, RowID: row.Row.ID}, nil
}

func newRelayServiceTestPublisher(t *testing.T, outbox *relayServiceTestOutbox, present bool) *relay.Publisher {
	t.Helper()
	publisher, err := relay.NewPublisher(relay.PublisherConfig{
		Team: "panemux", Outbox: outbox, Writer: outbox, Transport: relayServiceTransport{},
		Store: relayServiceCursorStore{present: present},
	})
	require.NoError(t, err)
	return publisher
}

func emptyRelayConfigReader(cfg *config.Config) func(func(*config.Config)) {
	return func(visit func(*config.Config)) { visit(cfg) }
}

func TestRelayServiceRunHandlesNilServiceAndLocalPublisher(t *testing.T) {
	var nilService *relayService
	nilService.Run(context.Background())

	cfg := relayTestConfig()
	t.Run("local publisher unavailable", func(t *testing.T) {
		service := &relayService{
			team: "panemux", readConfig: emptyRelayConfigReader(cfg), localErr: errors.New("no publisher"),
			retryInterval: time.Hour, scanInterval: time.Hour,
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { service.Run(ctx); close(done) }()
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("relay service did not stop")
		}
	})

	t.Run("local publisher supervised", func(t *testing.T) {
		outbox := &relayServiceTestOutbox{membersErr: errors.New("roster unavailable"), membersCalls: make(chan struct{}, 2)}
		service := &relayService{
			team: "panemux", readConfig: emptyRelayConfigReader(cfg),
			localPublisher: newRelayServiceTestPublisher(t, outbox, false),
			retryInterval:  time.Hour, scanInterval: time.Hour,
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { service.Run(ctx); close(done) }()
		select {
		case <-outbox.membersCalls:
		case <-time.After(time.Second):
			t.Fatal("local publisher did not run")
		}
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("relay service did not stop")
		}
	})
}

func TestSuperviseLocalPublisherRetriesFailuresAndStops(t *testing.T) {
	outbox := &relayServiceTestOutbox{membersErr: errors.New("roster unavailable"), membersCalls: make(chan struct{}, 4)}
	service := &relayService{
		localPublisher: newRelayServiceTestPublisher(t, outbox, false), retryInterval: time.Millisecond,
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { service.superviseLocalPublisher(ctx); close(done) }()
	for range 2 {
		select {
		case <-outbox.membersCalls:
		case <-time.After(time.Second):
			t.Fatal("local publisher did not retry")
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("local publisher supervisor did not stop")
	}
}

func TestSuperviseLocalPublisherStopsWhenRetryWaitIsCanceled(t *testing.T) {
	outbox := &relayServiceTestOutbox{membersErr: errors.New("roster unavailable"), membersCalls: make(chan struct{}, 1)}
	service := &relayService{
		localPublisher: newRelayServiceTestPublisher(t, outbox, false), retryInterval: time.Hour,
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { service.superviseLocalPublisher(ctx); close(done) }()
	select {
	case <-outbox.membersCalls:
	case <-time.After(time.Second):
		t.Fatal("local publisher did not run")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("local publisher supervisor did not stop")
	}
}

func TestSuperviseLocalPublisherReturnsWhenContextAlreadyDone(t *testing.T) {
	outbox := &relayServiceTestOutbox{}
	service := &relayService{
		localPublisher: newRelayServiceTestPublisher(t, outbox, true), retryInterval: time.Hour,
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	service.superviseLocalPublisher(ctx)
}

func TestRelayServiceKeepsExistingWorkerAcrossReconcile(t *testing.T) {
	cfg := relayTestConfig()
	cfg.SSHConnections["dev"] = config.SSHConnection{Host: "dev.example"}
	var reads atomic.Int32
	readConfig := func(visit func(*config.Config)) {
		reads.Add(1)
		visit(cfg)
	}
	var streamCalls atomic.Int32
	stream := func(ctx context.Context, _ host.Host, _ string, _ hostagent.RelayRowHandler) error {
		streamCalls.Add(1)
		<-ctx.Done()
		return ctx.Err()
	}
	router, err := relay.NewRouter(relay.RouterConfig{
		Team: "panemux", Links: func() map[string]relay.DestinationLink { return nil },
	})
	require.NoError(t, err)
	service := &relayService{
		team: "panemux", router: router, readConfig: readConfig, stream: stream,
		retryInterval: time.Hour, scanInterval: time.Millisecond,
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { service.Run(ctx); close(done) }()
	require.Eventually(t, func() bool { return streamCalls.Load() == 1 }, time.Second, time.Millisecond)
	require.Eventually(t, func() bool { return reads.Load() >= 3 }, time.Second, time.Millisecond)
	assert.Equal(t, int32(1), streamCalls.Load(), "reconciliation must not duplicate an existing worker")
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("relay service did not stop")
	}
}

func TestSuperviseRemoteStreamHandlesNilContextFailureAndRetry(t *testing.T) {
	service := &relayService{}
	service.superviseRemoteStream(context.Background(), host.Host("dev"))

	t.Run("context already done", func(t *testing.T) {
		called := false
		service := &relayService{
			team: "panemux",
			stream: func(context.Context, host.Host, string, hostagent.RelayRowHandler) error {
				called = true
				return nil
			},
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		service.superviseRemoteStream(ctx, host.Host("dev"))
		assert.True(t, called)
	})

	t.Run("stream failure retries", func(t *testing.T) {
		calls := make(chan struct{}, 4)
		service := &relayService{
			team: "panemux", retryInterval: time.Millisecond,
			stream: func(context.Context, host.Host, string, hostagent.RelayRowHandler) error {
				calls <- struct{}{}
				return errors.New("stream unavailable")
			},
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { service.superviseRemoteStream(ctx, host.Host("dev")); close(done) }()
		for range 2 {
			select {
			case <-calls:
			case <-time.After(time.Second):
				t.Fatal("remote stream did not retry")
			}
		}
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("remote stream supervisor did not stop")
		}
	})
}

func TestSuperviseRemoteStreamStopsWhenRetryWaitIsCanceled(t *testing.T) {
	calls := make(chan struct{}, 1)
	service := &relayService{
		team: "panemux", retryInterval: time.Hour,
		stream: func(context.Context, host.Host, string, hostagent.RelayRowHandler) error {
			calls <- struct{}{}
			return errors.New("stream unavailable")
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { service.superviseRemoteStream(ctx, host.Host("dev")); close(done) }()
	select {
	case <-calls:
	case <-time.After(time.Second):
		t.Fatal("remote stream did not run")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("remote stream supervisor did not stop")
	}
}

func TestWaitRelayRetry(t *testing.T) {
	assert.True(t, waitRelayRetry(context.Background(), time.Millisecond))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	assert.False(t, waitRelayRetry(ctx, time.Hour))
}
