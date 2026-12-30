package hostagent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"panemux/internal/host"
	"panemux/internal/hosttools"
)

var ErrProtocol = errors.New("agent protocol version mismatch")
var ErrMissing = errors.New("agent is not installed; install or enable to retry")
var ErrStopped = errors.New("agent stopped in this panemux process; use Enable to resume")

const toolHome = `set -eu
case "${HOME:-}" in /*) ;; *) echo 'cannot resolve absolute HOME' >&2; exit 1;; esac
dir="$HOME/.local/lib/panemux"
bin="$dir/panemux-agent"
`
const checkScript = toolHome + `
echo '::panemux-agent'
if [ ! -e "$bin" ]; then echo '{"missing":true}'; exit 0; fi
if [ -L "$bin" ] || [ ! -f "$bin" ]; then echo 'unsafe agent binary' >&2; exit 1; fi
exec "$bin" version
`
const platformScript = `set -eu
echo '::panemux-agent'
uname -s
uname -m
`
const recoveryStopScript = `
stop_agent() {
 if diagnostics=$("$bin" stop 2>&1); then return; else status=$?; fi
 printf '::panemux-agent-warning: old daemon stop failed (exit %s): ' "$status" >&2
 printf '%s' "$diagnostics" | tr '\n' ' ' >&2
 printf '\n' >&2
}
`
const installScript = toolHome + recoveryStopScript + `
umask 077
for path in "$HOME/.local" "$HOME/.local/lib" "$dir"; do
 if [ -L "$path" ]; then echo 'symlink in agent install path' >&2; exit 1; fi
 if [ ! -d "$path" ]; then mkdir "$path"; fi
 owner=$(ls -nd "$path" | awk '{print $3}')
 if [ "$owner" != "$(id -u)" ]; then echo 'agent directory has a different owner' >&2; exit 1; fi
done
chmod 700 "$dir"
if [ -L "$bin" ]; then echo 'unsafe agent binary' >&2; exit 1; fi
if [ -e "$bin" ]; then stop_agent; fi
tmp=$(mktemp "$dir/.agent.XXXXXXXX") || exit 1
retire_transfer() {
 status=$?
 if [ -n "$tmp" ] && [ -f "$tmp" ]; then
  chmod 600 "$tmp"
  old="$tmp.old"
  while [ -e "$old" ] || [ -L "$old" ]; do old="$old.old"; done
  mv "$tmp" "$old"
 fi
 exit "$status"
}
trap retire_transfer EXIT
cat > "$tmp"
chmod 700 "$tmp"
"$tmp" version
mv -f "$tmp" "$bin"
tmp=''
`
const startScript = toolHome + `
echo '::panemux-agent'
if [ ! -e "$bin" ]; then echo '{"missing":true}'; exit 0; fi
exec "$bin" start
`
const stopScript = toolHome + `
if [ ! -e "$bin" ]; then exit 0; fi
if [ -L "$bin" ]; then echo 'unsafe agent binary' >&2; exit 1; fi
exec "$bin" stop
`
const removeScript = toolHome + recoveryStopScript + `
if [ ! -e "$bin" ]; then exit 0; fi
if [ -L "$bin" ]; then echo 'unsafe agent binary' >&2; exit 1; fi
stop_agent
old="$bin.old"
while [ -e "$old" ] || [ -L "$old" ]; do old="$old.old"; done
mv "$bin" "$old"
`

const localEndpoint = "local"

type endpointKey struct {
	host     host.Host
	endpoint string
}

type Tool struct {
	missing           map[endpointKey]bool
	startLocks        map[host.Host]chan struct{}
	observationErrors map[clientKey]error
	input             host.InputExecutor
	Changed           func(host.Host)
	fallback          map[endpointKey]error
	stopped           map[endpointKey]bool
	source            Source
	mu                sync.Mutex
}

func NewTool(input host.InputExecutor, source Source) *Tool {
	return &Tool{input: input, source: source, fallback: map[endpointKey]error{}, stopped: map[endpointKey]bool{},
		observationErrors: map[clientKey]error{}, missing: map[endpointKey]bool{}, startLocks: map[host.Host]chan struct{}{}}
}

func (t *Tool) run(ctx context.Context, h host.Host, script string, input io.Reader) ([]byte, error) {
	out, err := t.input.RunInput(ctx, h, script, input)
	if err != nil {
		return nil, fmt.Errorf("panemux-agent operation: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return out, nil
}

type endpointInputExecutor interface {
	RunInputEndpoint(context.Context, host.Host, string, string, io.Reader, ...string) ([]byte, error)
}

type endpointIdentityProvider interface {
	EndpointIdentity(string) (string, bool)
}

func stateEndpoint(h host.Host, endpoint string) string {
	if h == host.Local {
		return localEndpoint
	}
	return endpoint
}

func stateKey(h host.Host, endpoint string) endpointKey {
	return endpointKey{host: h, endpoint: stateEndpoint(h, endpoint)}
}

// confirmedEndpoint returns the handshake identity operational state belongs
// to. When the pool has not connected yet, one fixed no-op input first completes
// connection establishment; the identity is read only after that. A remote input
// that cannot expose the handshake identity fails closed rather than mixing
// endpoint state under the host alias.
func (t *Tool) confirmedEndpoint(ctx context.Context, h host.Host) (string, error) {
	if h == host.Local {
		return localEndpoint, nil
	}
	provider, ok := t.input.(endpointIdentityProvider)
	if !ok {
		return "", errors.New("confirmed endpoint unavailable for remote host input")
	}
	if endpoint, confirmed := provider.EndpointIdentity(string(h)); confirmed {
		return endpoint, nil
	}
	if _, err := t.input.RunInput(ctx, h, ":", nil); err != nil {
		return "", fmt.Errorf("confirm host endpoint: %w", err)
	}
	if endpoint, confirmed := provider.EndpointIdentity(string(h)); confirmed {
		return endpoint, nil
	}
	return "", errors.New("confirmed endpoint unavailable after remote host connection")
}

func (t *Tool) runEndpoint(
	ctx context.Context, h host.Host, endpoint, script string, input io.Reader,
) ([]byte, error) {
	endpointInput, ok := t.input.(endpointInputExecutor)
	if !ok {
		return nil, errors.New("endpoint-scoped host input unavailable")
	}
	out, err := endpointInput.RunInputEndpoint(ctx, h, endpoint, script, input)
	if err != nil {
		return nil, fmt.Errorf("panemux-agent operation: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return out, nil
}

func (t *Tool) runForEndpoint(
	ctx context.Context, h host.Host, endpoint, script string, input io.Reader,
) ([]byte, error) {
	if h == host.Local {
		return t.run(ctx, h, script, input)
	}
	if endpoint == "" {
		return nil, errors.New("confirmed endpoint is required for remote host input")
	}
	return t.runEndpoint(ctx, h, endpoint, script, input)
}

func marked(out []byte) []byte {
	_, data, found := bytes.Cut(out, []byte("::panemux-agent\n"))
	if !found {
		return nil
	}
	return bytes.TrimSpace(data)
}

func (t *Tool) Check(ctx context.Context, h host.Host) hosttools.State {
	endpoint, err := t.confirmedEndpoint(ctx, h)
	if err != nil {
		return hosttools.State{Status: hosttools.Unknown, Error: err.Error()}
	}
	return t.checkEndpoint(ctx, h, endpoint)
}

func (t *Tool) checkEndpoint(ctx context.Context, h host.Host, endpoint string) hosttools.State {
	key := stateKey(h, endpoint)
	out, err := t.runForEndpoint(ctx, h, endpoint, checkScript, nil)
	if err != nil {
		return hosttools.State{Status: hosttools.Unknown, Error: err.Error()}
	}
	var result struct {
		Version  string `json:"version"`
		Protocol int    `json:"protocol"`
		Missing  bool   `json:"missing"`
	}
	if err = json.Unmarshal(marked(out), &result); err != nil {
		return hosttools.State{Status: hosttools.Invalid, Error: "invalid agent version response"}
	}
	if result.Missing {
		t.mu.Lock()
		t.missing[key] = true
		state := hosttools.State{Status: hosttools.Missing}
		if warning := t.fallback[key]; warning != nil {
			state.Error = warning.Error()
		}
		t.mu.Unlock()
		return state
	}
	state := hosttools.State{Version: result.Version, Status: hosttools.Installed}
	want := t.source.Version
	if want == "" {
		want = Version
	}
	if result.Protocol != Protocol || result.Version != want {
		state.Status = hosttools.Outdated
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.missing, key)
	fallback := t.fallback[key]
	for observation, err := range t.observationErrors {
		if observation.host == h && observation.endpoint == key.endpoint {
			fallback = errors.Join(fallback, err)
		}
	}
	if fallback != nil {
		state.Error = "SSH exec fallback: " + fallback.Error()
		if errors.Is(fallback, ErrProtocol) {
			state.Status = hosttools.Outdated
		}
	}
	return state
}

func (t *Tool) observationFallback(h host.Host, endpoint string, full bool, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.observationErrors[clientKey{host: h, endpoint: stateEndpoint(h, endpoint), full: full}] = err
}

func (t *Tool) setFallback(h host.Host, endpoint string, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.fallback[stateKey(h, endpoint)] = err
}

func (t *Tool) enabled(key endpointKey) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return !t.stopped[key]
}

func (t *Tool) Install(ctx context.Context, h host.Host) (hosttools.State, error) {
	endpoint, err := t.confirmedEndpoint(ctx, h)
	if err != nil {
		return hosttools.State{}, err
	}
	out, err := t.runForEndpoint(ctx, h, endpoint, platformScript, nil)
	if err != nil {
		return hosttools.State{}, err
	}
	fields := strings.Fields(string(marked(out)))
	if len(fields) != 2 {
		return hosttools.State{}, errors.New("invalid agent platform response")
	}
	goos := map[string]string{"Linux": goosLinux, "Darwin": goosDarwin}[fields[0]]
	arch := map[string]string{"x86_64": archAMD64, "aarch64": archARM64, archARM64: archARM64}[fields[1]]
	data, err := t.source.Binary(ctx, goos, arch)
	if err != nil {
		return hosttools.State{}, err
	}
	if t.Changed != nil {
		t.Changed(h)
	}
	out, err = t.runForEndpoint(ctx, h, endpoint, installScript, bytes.NewReader(data))
	if err != nil {
		return hosttools.State{}, err
	}
	t.reset(h, endpoint)
	t.setFallback(h, endpoint, recoveryWarning(out))
	return t.checkEndpoint(ctx, h, endpoint), nil
}

func (t *Tool) reset(h host.Host, endpoint string) {
	key := stateKey(h, endpoint)
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.stopped, key)
	delete(t.missing, key)
	delete(t.fallback, key)
	for observation := range t.observationErrors {
		if observation.host == h && observation.endpoint == key.endpoint {
			delete(t.observationErrors, observation)
		}
	}
}

func (t *Tool) Enable(ctx context.Context, h host.Host) (hosttools.State, error) {
	endpoint, err := t.confirmedEndpoint(ctx, h)
	if err != nil {
		return hosttools.State{}, err
	}
	t.reset(h, endpoint)
	if t.Changed != nil {
		t.Changed(h)
	}
	return t.checkEndpoint(ctx, h, endpoint), nil
}

func recoveryWarning(out []byte) error {
	for line := range strings.Lines(string(out)) {
		if text, ok := strings.CutPrefix(line, "::panemux-agent-warning: "); ok {
			return errors.New(strings.TrimSpace(text))
		}
	}
	return nil
}

func (t *Tool) Stop(ctx context.Context, h host.Host) error {
	return t.stopOrRemove(ctx, h, stopScript)
}
func (t *Tool) Remove(ctx context.Context, h host.Host) error {
	return t.stopOrRemove(ctx, h, removeScript)
}

func (t *Tool) stopOrRemove(ctx context.Context, h host.Host, script string) error {
	endpoint, err := t.confirmedEndpoint(ctx, h)
	if err != nil {
		return err
	}
	if t.Changed != nil {
		t.Changed(h)
	}
	out, err := t.runForEndpoint(ctx, h, endpoint, script, nil)
	if err != nil {
		return err
	}
	key := stateKey(h, endpoint)
	t.mu.Lock()
	t.stopped[key] = true
	t.fallback[key] = ErrStopped
	if script == removeScript {
		t.missing[key] = true
		t.fallback[key] = recoveryWarning(out)
	}
	t.mu.Unlock()
	return nil
}

func (t *Tool) start(ctx context.Context, h host.Host) (string, error) {
	endpoint, err := t.confirmedEndpoint(ctx, h)
	if err != nil {
		return "", err
	}
	return t.startWithEndpoint(ctx, h, endpoint)
}

func (t *Tool) startEndpoint(ctx context.Context, h host.Host, endpoint string) (string, error) {
	if endpoint == "" && h != host.Local {
		return "", errors.New("confirmed endpoint is required for an endpoint-bound agent write")
	}
	return t.startWithEndpoint(ctx, h, endpoint)
}

func (t *Tool) startWithEndpoint(ctx context.Context, h host.Host, endpoint string) (string, error) {
	endpoint = stateEndpoint(h, endpoint)
	t.mu.Lock()
	if t.startLocks[h] == nil {
		t.startLocks[h] = make(chan struct{}, 1)
	}
	lock := t.startLocks[h]
	t.mu.Unlock()
	select {
	case lock <- struct{}{}:
		defer func() { <-lock }()
	case <-ctx.Done():
		return "", fmt.Errorf("wait for agent startup: %w", ctx.Err())
	}
	key := stateKey(h, endpoint)
	if !t.enabled(key) {
		return "", ErrStopped
	}
	t.mu.Lock()
	missing := t.missing[key]
	t.mu.Unlock()
	if missing {
		return "", ErrMissing
	}
	out, err := t.runForEndpoint(ctx, h, endpoint, startScript, nil)
	if err != nil {
		return "", err
	}
	var result struct {
		Socket  string `json:"socket"`
		Missing bool   `json:"missing"`
	}
	if err = json.Unmarshal(marked(out), &result); err != nil {
		return "", errors.New("invalid agent socket response")
	}
	if result.Missing {
		t.mu.Lock()
		t.missing[key] = true
		t.mu.Unlock()
		return "", ErrMissing
	}
	if !strings.HasPrefix(result.Socket, "/") || strings.ContainsAny(result.Socket, "\x00\r\n") {
		return "", errors.New("invalid agent socket response")
	}
	return result.Socket, nil
}
