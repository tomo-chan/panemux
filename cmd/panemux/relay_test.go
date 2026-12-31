package main

import (
	"context"
	"errors"
	"sync"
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
	cfg.AgentBoard.Enabled = true
	cfg.AgentBoard.Team = "panemux"
	cfg.SSHConnections = map[string]config.SSHConnection{}
	return cfg
}

func TestSetupRelayDisabledAndEnabledComposition(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	cfg := relayTestConfig()
	cfg.AgentBoard.Enabled = false
	assert.Nil(t, setupRelay(cfg, nil, nil, nil, nil, nil))
	cfg.AgentBoard.Enabled = true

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
