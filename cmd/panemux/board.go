package main

import (
	"fmt"
	"log"
	"panemux/internal/agmsg"
	"panemux/internal/board"
	"panemux/internal/config"
	"panemux/internal/host"
	"panemux/internal/hostexec"
	"panemux/internal/hosttools"
	"panemux/internal/session"
	"panemux/internal/sshconfig"
	"strings"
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
func setupBoard(
	cfg *config.Config, execution *hostexec.Pool, tools *hosttools.Service,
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
	routing := newBoardRouting(readConfig, execution, tools)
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
	client   *agmsg.Client
	endpoint string
}

// boardEndpointIdentity is the relay's practical definition of "the same
// destination": the effective SSH hostname, port, and remote user after
// merging ssh_connections over ~/.ssh/config. Credentials, key files,
// known_hosts files, and proxy routes can change without moving the agmsg
// store, so they deliberately do not invalidate its cursor. An unresolvable
// entry is keyed only by name until it becomes resolvable; it cannot have an
// agmsg store while panemux cannot dial it.
func boardEndpointIdentity(name string, connections map[string]config.SSHConnection) string {
	resolved, err := session.ResolveSSHConfig(name, connections, sshconfig.DefaultPath())
	if err != nil {
		return "unresolvable:" + name
	}
	port := resolved.Port
	if port == 0 {
		port = 22
	}
	return fmt.Sprintf("ssh:%q:%q:%d", strings.ToLower(resolved.Host), resolved.User, port)
}

// Live routing is scheduled only for boards enabled at startup.
func newBoardRouting(
	readConfig func(func(*config.Config)), execution *hostexec.Pool, tools *hosttools.Service,
) func() board.Routing {
	var clientsMu sync.Mutex
	clients := map[host.Host]boardClientState{}
	return func() board.Routing {
		result := board.Routing{
			PaneHosts: map[string]string{}, Clients: map[string]board.MessageClient{}, Endpoints: map[string]string{},
		}
		targets := []host.Host{}
		connections := map[string]config.SSHConnection{}
		readConfig(func(current *config.Config) {
			targets = append(targets, host.Local)
			for name, connection := range current.SSHConnections {
				connections[name] = connection
				targets = append(targets, host.Host(name))
			}
			result.PaneHosts = configuredBoardPanes(current, false)
		})
		clientsMu.Lock()
		defer clientsMu.Unlock()
		for _, target := range targets {
			endpoint := "local"
			if target != host.Local {
				endpoint = boardEndpointIdentity(string(target), connections)
			}
			result.Endpoints[target.BoardID()] = endpoint
			state := clients[target]
			if state.client == nil || state.endpoint != endpoint {
				var begin func() (func(), error)
				var revision func() uint64
				if tools != nil {
					begin = func() (func(), error) { return tools.BeginCall(hosttools.AgmsgTool, target) }
					revision = func() uint64 { return tools.Revision(hosttools.AgmsgTool, target) }
				}
				state = boardClientState{endpoint: endpoint, client: agmsg.NewClient(agmsg.ClientConfig{
					HostID: target.BoardID(), BeginCall: begin, Revision: revision, AbsentRetryAfter: boardAbsentRetryAfter,
					Runner: host.Bind(execution.WithoutDialWait(), target), SendRunner: host.Bind(execution, target),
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
func persistBoardCursors(entries []board.CursorEntry) {
	path, err := board.DefaultCursorFilePath()
	if err != nil {
		log.Printf("Warning: agent board: resolving relay cursor file path: %v", err)
		return
	}
	if err := board.SaveCursorFile(path, entries); err != nil {
		log.Printf("Warning: agent board: persisting relay cursor: %v", err)
	}
}
