package main

import (
	"context"
	"fmt"
	"log"
	"os"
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

// boardSSHConfigParseHosts is a seam for the scaling tests. Production uses
// the real parser; the tracker below calls it at most once for one observed
// file revision, never once per host per relay pass.
var boardSSHConfigParseHosts = sshconfig.ParseHosts

// boardShallowDestination is only the target's hostname/user/port overlay.
// It is an invalidation trigger for the pooled transport, not the relay's
// endpoint identity: identity comes from the verified SSH host key and login
// user after the handshake. ProxyJump and ProxyCommand are deliberately
// absent, so a broken or edited route cannot move cursor ownership.
type boardShallowDestination struct {
	host string
	user string
	port int
}

type boardSSHConfigTracker struct {
	hosts        map[string]sshconfig.Host
	destinations map[string]boardShallowDestination
	path         string
	fingerprint  string
	loaded       bool
}

func newBoardSSHConfigTracker(path string) *boardSSHConfigTracker {
	return &boardSSHConfigTracker{
		path: path, hosts: map[string]sshconfig.Host{}, destinations: map[string]boardShallowDestination{},
	}
}

func boardSSHConfigFingerprint(path string) string {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "missing"
		}
		return "unreadable"
	}
	return fmt.Sprintf("%d:%d", info.Size(), info.ModTime().UnixNano())
}

// refresh reparses the SSH config only when its file fingerprint changes,
// then forgets pooled connections whose shallow target changed. The file is
// never resolved recursively here: transport routes belong to dialing, while
// this tracker only notices that the target itself may now be elsewhere.
func (t *boardSSHConfigTracker) refresh(connections map[string]config.SSHConnection, execution *hostexec.Pool) {
	fingerprint := boardSSHConfigFingerprint(t.path)
	if !t.loaded || fingerprint != t.fingerprint {
		if hosts, err := boardSSHConfigParseHosts(t.path); err == nil {
			t.hosts = make(map[string]sshconfig.Host, len(hosts))
			for _, host := range hosts {
				t.hosts[host.Name] = host
			}
		}
		t.fingerprint = fingerprint
		t.loaded = true
	}
	for name, connection := range connections {
		destination := boardShallowDestinationFor(name, connection, t.hosts)
		previous, known := t.destinations[name]
		if known && previous != destination {
			execution.Forget(name)
		}
		t.destinations[name] = destination
	}
	for name := range t.destinations {
		if _, exists := connections[name]; !exists {
			delete(t.destinations, name)
		}
	}
}

func boardShallowDestinationFor(
	name string, connection config.SSHConnection, hosts map[string]sshconfig.Host,
) boardShallowDestination {
	destination := boardShallowDestination{
		host: strings.ToLower(connection.Host), user: connection.User, port: connection.Port,
	}
	if host, exists := hosts[name]; exists {
		if destination.host == "" {
			destination.host = strings.ToLower(host.Hostname)
		}
		if destination.user == "" {
			destination.user = host.User
		}
		if destination.port == 0 {
			destination.port = host.Port
		}
	}
	if destination.port == 0 {
		destination.port = 22
	}
	return destination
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

// Live routing is scheduled only for boards enabled at startup.
func newBoardRouting(
	readConfig func(func(*config.Config)), execution *hostexec.Pool, tools *hosttools.Service,
) func() board.Routing {
	var clientsMu sync.Mutex
	clients := map[host.Host]boardClientState{}
	tracker := newBoardSSHConfigTracker(sshconfig.DefaultPath())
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
		tracker.refresh(connections, execution)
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
