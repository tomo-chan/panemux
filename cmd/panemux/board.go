package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"panemux/internal/agmsg"
	"panemux/internal/board"
	"panemux/internal/config"
	"panemux/internal/host"
	"panemux/internal/hostagent"
	"panemux/internal/hostexec"
	"panemux/internal/hosttools"
	"panemux/internal/session"
	"sync"
	"time"
)

const (
	defaultBoardPollInterval     = 5 * time.Second
	defaultBoardPollPageSize     = 200
	defaultBoardBackfillPageSize = 1000
	defaultBoardAbsentRetryAfter = agmsg.DefaultAbsentRetryAfter
)

// boardAbsentRetryAfter is a variable so production-composition tests can use
// a short rediscovery delay without changing the production default.
var boardAbsentRetryAfter = defaultBoardAbsentRetryAfter

// setupBoard composes the cross-host messaging relay. A client is retained
// even when its host cannot be reached at startup; polling retries through the pool.
func setupBoard(
	cfg *config.Config, execution *hostexec.Pool, tools *hosttools.Service,
	readers ...func(func(*config.Config)),
) *board.Relay {
	return setupBoardWithAgentWriter(cfg, execution, tools, nil, readers...)
}

type hostAgentWriteFunc func(context.Context, string, string, hostagent.WriteRequest) error

func setupBoardWithAgentWriter(
	cfg *config.Config, execution *hostexec.Pool, tools *hosttools.Service, writeAgent hostAgentWriteFunc,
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
	routing := newBoardRouting(readConfig, execution, tools, writeAgent)
	relay := board.NewRelay(board.RelayConfig{
		Team: cfg.AgentBoard.Team, CurrentRouting: routing, PaneHosts: paneHosts,
		PollPageSize:     defaultBoardPollPageSize,
		BackfillPageSize: defaultBoardBackfillPageSize,
		PersistCursors:   persistBoardCursors,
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
	client   *agmsg.Client
	endpoint string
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

func boardAgentWriter(
	target host.Host, endpoint string, writeAgent hostAgentWriteFunc,
) func(context.Context, board.MessageWrite) error {
	if target == host.Local || writeAgent == nil {
		return nil
	}
	return func(ctx context.Context, message board.MessageWrite) error {
		err := writeAgent(ctx, string(target), endpoint, hostagent.WriteRequest{
			ID: hostagent.WriteID{
				SourceEndpoint: message.ID.SourceEndpoint,
				Team:           message.ID.Team,
				RowID:          message.ID.RowID,
			},
			Team: message.Team, From: message.From, To: message.To, Body: message.Body,
		})
		if errors.Is(err, hostagent.ErrMissing) {
			return fmt.Errorf("%w: %w", board.ErrMessageWriterMissing, err)
		}
		return err
	}
}

// Live routing is scheduled only for boards enabled at startup.
func newBoardRouting(
	readConfig func(func(*config.Config)), execution *hostexec.Pool, tools *hosttools.Service,
	writeAgent hostAgentWriteFunc,
) func() board.Routing {
	var clientsMu sync.Mutex
	clients := map[host.Host]boardClientState{}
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
				sendExecutor := host.Executor(execution)
				if target != host.Local && endpoint != "" {
					pollExecutor = boardEndpointExecutor{pool: execution, endpoint: endpoint}
					sendExecutor = boardEndpointExecutor{pool: execution, endpoint: endpoint, waitDial: true}
				}
				state = boardClientState{endpoint: endpoint, client: agmsg.NewClient(agmsg.ClientConfig{
					HostID: target.BoardID(), BeginCall: begin, Revision: revision, AbsentRetryAfter: boardAbsentRetryAfter,
					Runner: host.Bind(pollExecutor, target), SendRunner: host.Bind(sendExecutor, target),
					WriteAgent: boardAgentWriter(target, endpoint, writeAgent),
				})}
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
