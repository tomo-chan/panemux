package main

import (
	"context"
	"fmt"
	"log"
	"panemux/internal/agmsg"
	"panemux/internal/board"
	"panemux/internal/config"
	"panemux/internal/host"
	"panemux/internal/hostexec"
	"panemux/internal/hosttools"
	"panemux/internal/relay"
	"panemux/internal/session"
	"sync"
	"time"
)

const (
	defaultBoardPollInterval     = 5 * time.Second
	defaultBoardPollLimit        = 200
	defaultBoardBackfillLimit    = 1000
	defaultBoardAbsentRetryAfter = agmsg.DefaultAbsentRetryAfter
)

// boardAbsentRetryAfter is a variable so production-composition tests can use
// a short rediscovery delay without changing the production default.
var boardAbsentRetryAfter = defaultBoardAbsentRetryAfter

// setupBoard composes the cross-host messaging relay. A client is retained
// even when its host cannot be reached at startup; polling retries through the pool.
// writeViaAgent delivers a relay write to a remote host's agent; the local
// host's writes instead go through the composition's own in-process sink, so
// both share one write contract.
func setupBoard(
	cfg *config.Config, execution *hostexec.Pool, tools *hosttools.Service,
	writeViaAgent func(context.Context, host.Host, relay.Write) error,
	readers ...func(func(*config.Config)),
) *board.Relay {
	if !cfg.AgentBoard.Enabled {
		return nil
	}
	paneHosts := configuredBoardPanes(cfg, true)
	readConfig := func(visit func(*config.Config)) { visit(cfg) }
	if len(readers) > 0 {
		readConfig = readers[0]
	}
	routing := newBoardRouting(readConfig, execution, tools, writeViaAgent)
	relay := board.NewRelay(board.RelayConfig{
		Team: cfg.AgentBoard.Team, CurrentRouting: routing, PaneHosts: paneHosts,
		Limit: defaultBoardPollLimit, BackfillLimit: defaultBoardBackfillLimit, PersistCursors: persistBoardCursors,
	})
	if path, err := board.DefaultCursorFilePath(); err == nil {
		if entries, err := board.LoadCursorFile(path); err == nil {
			relay.LoadCursors(entries)
		} else {
			log.Printf("Warning: agent board: loading relay cursor file: %v", err)
		}
	}
	return relay
}

func configuredBoardPanes(cfg *config.Config, warn bool) map[string]string {
	paneHosts := map[string]string{}
	for _, pane := range cfg.AllPanes() {
		if !cfg.AgentBoard.Enabled {
			continue
		}
		target, ok := boardHostForPane(cfg, pane)
		if !ok {
			if warn {
				log.Printf("Warning: agent board: pane %q is excluded; "+
					"add an entry named %q to ssh_connections to enable its board", pane.ID, pane.Connection)
			}
			continue
		}
		paneHosts[pane.ID] = target.BoardID()
	}
	return paneHosts
}

type boardClientState struct {
	client   *relayHostClient
	endpoint string
}

// writeBackend selects the one write path a host uses. There is no fallback
// to the retired SSH-exec send.sh path: a second write path would escape the
// sink's duplicate suppression, so a host whose agent cannot accept writes is
// simply a non-delivery (design FR5).
func writeBackend(
	target host.Host,
	writeViaAgent func(context.Context, host.Host, relay.Write) error,
	localSink *relay.LazySink,
) func(context.Context, relay.Write) error {
	if target == host.Local {
		return localSink.Write
	}
	return func(ctx context.Context, write relay.Write) error {
		if writeViaAgent == nil {
			return fmt.Errorf("no host agent write path configured for host %q", target.BoardID())
		}
		return writeViaAgent(ctx, target, write) //nolint:wrapcheck // transparent composition seam
	}
}

// boardEndpointExecutor binds cursor-carrying relay traffic to the endpoint
// identity that routing used for the client. If the pool swaps in a replacement
// connection after routing but before execution, the command is rejected rather
// than letting the old endpoint's cursor read or advance on the new host.
type boardEndpointExecutor struct {
	pool     *hostexec.Pool
	endpoint string
	waitDial bool
}

func (e boardEndpointExecutor) Run(
	ctx context.Context, target host.Host, script string, args ...string,
) ([]byte, error) {
	if e.waitDial {
		return e.pool.RunEndpoint(ctx, target, e.endpoint, script, args...) //nolint:wrapcheck // preserve execution errors
	}
	return e.pool.RunEndpointWithoutDialWait( //nolint:wrapcheck // preserve execution errors
		ctx, target, e.endpoint, script, args...)
}

// relayHostClient is the per-host composite the relay drives: reads stay on
// the lease-admitted agmsg client, while writes carry the source-shaped
// relay.Write identity through the host's sink path (the host agent's write
// RPC remotely, the server's in-process sink locally). Write admission
// mirrors the retired send path: unleased writes take the agmsg-tool
// admission themselves, while leased writes inherit the batch's admission.
type relayHostClient struct {
	reader *agmsg.Client
	begin  func() (func(), error)
	write  func(context.Context, relay.Write) error
	id     string
}

func (c *relayHostClient) HostID() string { return c.id }

func (c *relayHostClient) Since(ctx context.Context, team, after string, limit int) ([]board.Row, error) {
	return c.reader.Since(ctx, team, after, limit) //nolint:wrapcheck // transparent composite seam
}

func (c *relayHostClient) WriteMessage(ctx context.Context, write relay.Write) error {
	//coverage:exempt an empty closure body has no statements for Go coverage to count
	release := func() {}
	if c.begin != nil {
		var err error
		release, err = c.begin()
		if err != nil {
			return err
		}
	}
	defer release()
	return c.write(ctx, write)
}

func (c *relayHostClient) LeaseMessages() (board.MessageClient, func(), error) {
	reader, release, err := c.reader.LeaseMessages()
	if err != nil {
		return nil, nil, err //nolint:wrapcheck // transparent composite seam
	}
	return leasedRelayHostClient{relayHostClient: c, reader: reader}, release, nil
}

type leasedRelayHostClient struct {
	*relayHostClient
	reader board.MessageReader
}

func (c leasedRelayHostClient) Since(ctx context.Context, team, after string, limit int) ([]board.Row, error) {
	return c.reader.Since(ctx, team, after, limit) //nolint:wrapcheck // transparent lease seam
}

func (c leasedRelayHostClient) WriteMessage(ctx context.Context, write relay.Write) error {
	return c.write(ctx, write)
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

// Live routing is scheduled only for boards enabled at startup.
func newBoardRouting(
	readConfig func(func(*config.Config)), execution *hostexec.Pool, tools *hosttools.Service,
	writeViaAgent func(context.Context, host.Host, relay.Write) error,
) func() board.Routing {
	var clientsMu sync.Mutex
	clients := map[host.Host]boardClientState{}
	localSink := serverLocalSink()
	return func() board.Routing {
		result := board.Routing{
			PaneHosts: map[string]string{}, Clients: map[string]board.MessageClient{}, Endpoints: map[string]string{},
		}
		targets := []host.Host{}
		readConfig(func(current *config.Config) {
			targets = append(targets, host.Local)
			for name := range current.SSHConnections {
				targets = append(targets, host.Host(name))
			}
			result.PaneHosts = configuredBoardPanes(current, false)
		})
		clientsMu.Lock()
		defer clientsMu.Unlock()
		for _, target := range targets {
			endpoint := "local"
			if target != host.Local {
				endpoint = ""
				if identity, confirmed := execution.EndpointIdentity(string(target)); confirmed {
					endpoint = identity
				} else {
					execution.EnsureConnect(string(target))
				}
			}
			result.Endpoints[target.BoardID()] = endpoint
			state := clients[target]
			if state.client == nil || (endpoint != "" && state.endpoint != endpoint) {
				var begin func() (func(), error)
				var revision func() uint64
				if tools != nil {
					begin = func() (func(), error) { return tools.BeginCall(hosttools.AgmsgTool, target) }
					revision = func() uint64 { return tools.Revision(hosttools.AgmsgTool, target) }
				}
				pollExecutor := host.Executor(execution.WithoutDialWait())
				if target != host.Local && endpoint != "" {
					pollExecutor = boardEndpointExecutor{pool: execution, endpoint: endpoint}
				}
				reader := agmsg.NewClient(agmsg.ClientConfig{
					HostID: target.BoardID(), BeginCall: begin, Revision: revision, AbsentRetryAfter: boardAbsentRetryAfter,
					Runner: host.Bind(pollExecutor, target),
				})
				write := writeBackend(target, writeViaAgent, localSink)
				state = boardClientState{endpoint: endpoint, client: &relayHostClient{
					id: target.BoardID(), reader: reader, begin: begin, write: write,
				}}
				clients[target] = state
			}
			result.Clients[target.BoardID()] = state.client
		}
		return result
	}
}

func boardHostForPane(cfg *config.Config, pane *config.PaneConfig) (host.Host, bool) {
	if pane.Type == string(session.TypeSSH) || pane.Type == string(session.TypeSSHTmux) {
		_, ok := cfg.SSHConnections[pane.Connection]
		return host.Host(pane.Connection), ok
	}
	return host.Local, true
}
func persistBoardCursors(entries []board.CursorEntry) error {
	path, err := board.DefaultCursorFilePath()
	if err != nil {
		log.Printf("Warning: agent board: resolving relay cursor file path: %v", err)
		return fmt.Errorf("resolving relay cursor file path: %w", err)
	}
	if err := board.SaveCursorFile(path, entries); err != nil {
		log.Printf("Warning: agent board: persisting relay cursor: %v", err)
		return fmt.Errorf("saving relay cursor file: %w", err)
	}
	return nil
}
