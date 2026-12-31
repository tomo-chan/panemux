package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"panemux/internal/agmsg"
	"panemux/internal/config"
	"panemux/internal/host"
	"panemux/internal/hostagent"
	"panemux/internal/hostexec"
	"panemux/internal/hosttools"
	"panemux/internal/relay"
)

const (
	defaultRelayRetryInterval = 5 * time.Second
	defaultRelayScanInterval  = 5 * time.Second
)

type relayStreamFunc func(context.Context, host.Host, string, hostagent.RelayRowHandler) error
type relayWriteFunc func(context.Context, host.Host, relay.Write) error
type relayRosterFunc func(context.Context, host.Host, string) ([]string, error)

// relayService is panemux's Router plus the supervised publishers/streams for
// its own host and every configured SSH host. It replaces the retired polling
// relay: remote outboxes belong to their agents, while the local outbox uses
// the same Publisher implementation in process.
type relayService struct {
	localErr       error
	router         *relay.Router
	readConfig     func(func(*config.Config))
	stream         relayStreamFunc
	localPublisher *relay.Publisher
	team           string
	retryInterval  time.Duration
	scanInterval   time.Duration
}

func (s *relayService) Status() relay.DeliveryStatus {
	if s == nil || s.router == nil {
		return relay.DeliveryStatus{ByDestination: map[string]relay.DestinationDeliveryStatus{}}
	}
	return s.router.Status()
}

// setupRelay composes the cross-host relay. The function still receives the
// execution/tool pool pieces used by the surrounding composition even though
// the outbox design no longer reads remote agmsg stores through them; keeping
// the signature narrow and explicit makes that removal visible in tests.
func setupRelay(
	cfg *config.Config, _ *hostexec.Pool, _ *hosttools.Service,
	writeViaAgent relayWriteFunc, rosterViaAgent relayRosterFunc, streamViaAgent relayStreamFunc,
	readers ...func(func(*config.Config)),
) *relayService {
	if !cfg.Relay.Enabled {
		return nil
	}
	readConfig := func(visit func(*config.Config)) { visit(cfg) }
	if len(readers) > 0 {
		readConfig = readers[0]
	}
	localTransport := agmsg.LocalRelayTransport{}
	localSink := serverLocalSink()
	router, err := relay.NewRouter(relay.RouterConfig{
		Team: cfg.Relay.Team,
		Links: func() map[string]relay.DestinationLink {
			return relayDestinationLinks(readConfig, writeViaAgent, rosterViaAgent, localSink, localTransport)
		},
	})
	if err != nil {
		log.Printf("Warning: relay: composition invalid: %v", err)
		return nil
	}
	service := &relayService{
		team: cfg.Relay.Team, router: router, readConfig: readConfig, stream: streamViaAgent,
		retryInterval: defaultRelayRetryInterval, scanInterval: defaultRelayScanInterval,
	}
	cursorPath, err := relay.OutboxCursorPath(relay.ServerScope)
	if err != nil {
		service.localErr = err
		return service
	}
	publisher, err := relay.NewPublisher(relay.PublisherConfig{
		Team: cfg.Relay.Team, Outbox: localTransport, Writer: localTransport,
		Transport: relay.InProcessTransport{Router: router, SourceHost: host.Local.HostID()},
		Store:     relay.FileCursorStore{Path: cursorPath},
	})
	//coverage:exempt NewRouter already rejects an invalid team and every dependency above is non-nil
	if err != nil {
		service.localErr = err
		return service
	}
	service.localPublisher = publisher
	return service
}

// serverLocalSink composes the in-process sink owning the server-scoped write
// log for this host. It is lazy for the same reason as the agent's: a broken
// state file must not keep the whole relay composition from starting.
func serverLocalSink() *relay.LazySink {
	return relay.NewLazySink(func() (*relay.Sink, error) {
		path, err := relay.WriteLogPath(relay.ServerScope)
		if err != nil {
			return nil, err //nolint:wrapcheck // transparent state-path contract
		}
		return relay.NewFileSink(path, agmsg.LocalRelayTransport{})
	})
}

type localDestinationLink struct {
	sink      *relay.LazySink
	transport agmsg.LocalRelayTransport
}

func (l localDestinationLink) Write(ctx context.Context, write relay.Write) error {
	return l.sink.Write(ctx, write) //nolint:wrapcheck // transparent in-process destination seam
}

func (l localDestinationLink) Members(ctx context.Context, team string) ([]string, error) {
	return l.transport.Members(ctx, team) //nolint:wrapcheck // transparent in-process destination seam
}

type remoteDestinationLink struct {
	write  relayWriteFunc
	roster relayRosterFunc
	target host.Host
}

func classifyRelayDestinationError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, hostagent.ErrWriterUnavailable) {
		return fmt.Errorf("%w: %w", relay.ErrDestinationUnavailable, err)
	}
	return err
}

func (l remoteDestinationLink) Write(ctx context.Context, write relay.Write) error {
	if l.write == nil {
		return fmt.Errorf("%w: no host agent write path configured", relay.ErrDestinationUnavailable)
	}
	return classifyRelayDestinationError(l.write(ctx, l.target, write))
}

func (l remoteDestinationLink) Members(ctx context.Context, team string) ([]string, error) {
	if l.roster == nil {
		return nil, fmt.Errorf("%w: no host agent roster path configured", relay.ErrDestinationUnavailable)
	}
	members, err := l.roster(ctx, l.target, team)
	return members, classifyRelayDestinationError(err)
}

func relayDestinationLinks(
	readConfig func(func(*config.Config)), write relayWriteFunc, roster relayRosterFunc,
	localSink *relay.LazySink, localTransport agmsg.LocalRelayTransport,
) map[string]relay.DestinationLink {
	links := map[string]relay.DestinationLink{
		host.Local.HostID(): localDestinationLink{sink: localSink, transport: localTransport},
	}
	readConfig(func(current *config.Config) {
		for name := range current.SSHConnections {
			target := host.Host(name)
			links[target.HostID()] = remoteDestinationLink{target: target, write: write, roster: roster}
		}
	})
	return links
}

func (s *relayService) configuredRemoteHosts() []host.Host {
	var names []string
	s.readConfig(func(current *config.Config) {
		for name := range current.SSHConnections {
			names = append(names, name)
		}
	})
	hosts := make([]host.Host, 0, len(names))
	for _, name := range names {
		hosts = append(hosts, host.Host(name))
	}
	return hosts
}

// Run supervises the local publisher and one independent stream worker per
// configured remote host until ctx ends. Hosts added to ssh_connections join
// later; removed hosts are canceled without affecting the remaining workers.
func (s *relayService) Run(ctx context.Context) {
	if s == nil {
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	if s.localPublisher != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.superviseLocalPublisher(runCtx)
		}()
	} else if s.localErr != nil {
		log.Printf("Warning: relay: local publisher unavailable: %v", s.localErr)
	}

	workers := map[host.Host]context.CancelFunc{}
	var workerWG sync.WaitGroup
	reconcile := func() {
		desired := map[host.Host]bool{}
		for _, target := range s.configuredRemoteHosts() {
			desired[target] = true
			if _, exists := workers[target]; exists {
				continue
			}
			workerCtx, stop := context.WithCancel(runCtx)
			workers[target] = stop
			workerWG.Add(1)
			go func(target host.Host) {
				defer workerWG.Done()
				s.superviseRemoteStream(workerCtx, target)
			}(target)
		}
		for target, stop := range workers {
			if desired[target] {
				continue
			}
			stop()
			delete(workers, target)
		}
	}
	reconcile()
	ticker := time.NewTicker(s.scanInterval)
	defer ticker.Stop()
	for {
		select {
		case <-runCtx.Done():
			for _, stop := range workers {
				stop()
			}
			workerWG.Wait()
			wg.Wait()
			return
		case <-ticker.C:
			reconcile()
		}
	}
}

func (s *relayService) superviseLocalPublisher(ctx context.Context) {
	for {
		if err := s.localPublisher.Run(ctx); err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("Warning: relay: local publisher: %v", err)
		}
		if !waitRelayRetry(ctx, s.retryInterval) {
			return
		}
	}
}

func (s *relayService) superviseRemoteStream(ctx context.Context, target host.Host) {
	if s.stream == nil {
		return
	}
	for {
		err := s.stream(ctx, target, s.team, func(rowCtx context.Context, row relay.HistoryRow) (string, error) {
			return s.router.HandleRow(rowCtx, target.HostID(), row) //nolint:wrapcheck // transparent router seam
		})
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Printf("Warning: relay: host %q stream: %v", target.HostID(), err)
		}
		if !waitRelayRetry(ctx, s.retryInterval) {
			return
		}
	}
}

func waitRelayRetry(ctx context.Context, interval time.Duration) bool {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
