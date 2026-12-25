package hosttools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"panemux/internal/fileops"
	"panemux/internal/homedir"
	hostpkg "panemux/internal/host"
)

// Updating a host's codex permission hook by itself (issue #402). On a host
// whose menu turned it on, a check that finds the hook differs from the one
// this panemux embeds (Update) runs Update: the check when the host's menu
// opens, and one made after panemux starts, on the host's first successful
// collection. A host without the hook is never installed to, and each host
// is updated by itself at most once per process, whatever came of it;
// Update in the menu still works.

const (
	codexHookAutoFileName    = "codex-hook.json"
	codexHookAutoFileVersion = 1
	codexHookAutoFileMode    = 0o600
)

// CodexHookAutoStore keeps the hosts whose hook is updated by itself, in
// ~/.config/panemux/codex-hook.json. It reads the file on every use; a file
// it cannot read is an error and is never written over.
type CodexHookAutoStore struct {
	path string
	mu   sync.Mutex
}

type codexHookAutoFile struct {
	AutoUpdate []string `json:"auto_update"`
	Version    int      `json:"version"`
}

// NewCodexHookAutoStore returns a store for the file at path, or for
// ~/.config/panemux/codex-hook.json when path is "".
func NewCodexHookAutoStore(path string) *CodexHookAutoStore {
	return &CodexHookAutoStore{path: path}
}

// Enabled reports whether host's hook is updated by itself.
func (s *CodexHookAutoStore) Enabled(host string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	hosts, err := s.readLocked()
	return slices.Contains(hosts, host), err
}

// Set turns updating host's hook by itself on or off.
func (s *CodexHookAutoStore) Set(host string, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	hosts, err := s.readLocked()
	if err != nil {
		return err
	}
	hosts = slices.DeleteFunc(hosts, func(h string) bool { return h == host })
	if on {
		hosts = append(hosts, host)
	}
	slices.Sort(hosts)
	file := codexHookAutoFile{Version: codexHookAutoFileVersion, AutoUpdate: append([]string{}, hosts...)}
	data, err := json.Marshal(file)
	//coverage:exempt a version and a list of strings always marshal
	if err != nil {
		return fmt.Errorf("encoding codex hook settings file: %w", err)
	}
	return fileops.AtomicWrite(resolveRecordsWriteTarget(s.path), data, codexHookAutoFileMode, "codex hook settings file")
}

func (s *CodexHookAutoStore) readLocked() ([]string, error) {
	if s.path == "" {
		home, err := homedir.Dir()
		if err != nil {
			return nil, fmt.Errorf("getting home directory: %w", err)
		}
		s.path = filepath.Join(home, ".config", "panemux", codexHookAutoFileName)
	}
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading codex hook settings file: %w", err)
	}
	var file codexHookAutoFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("parsing codex hook settings file: %w", err)
	}
	if file.Version != codexHookAutoFileVersion {
		return nil, fmt.Errorf("unsupported codex hook settings file version %d", file.Version)
	}
	return file.AutoUpdate, nil
}

// codexHookAuto is what this process did by itself about one host's hook;
// Service.mu guards it.
type codexHookAuto struct {
	// err is why the update failed; updated is that it succeeded.
	err string
	// checked is that the check after start was made; tried that an update
	// was.
	checked, tried, updated bool
}

// SetCodexHookAuto turns updating host's hook by itself on or off.
func (s *Service) SetCodexHookAuto(host string, on bool) error {
	if err := s.checkHost(hostpkg.Host(host)); err != nil {
		return err
	}
	if s.opts.CodexHookAuto == nil {
		return errors.New("codex hook settings are not kept")
	}
	if err := s.opts.CodexHookAuto.Set(host, on); err != nil {
		return err
	}
	s.mu.Lock()
	known, ok := s.states[callKey{CodexHookTool, hostpkg.Host(host)}]
	s.mu.Unlock()
	if ok {
		s.noteState(CodexHookTool, hostpkg.Host(host), known.token, s.withCodexHookAuto(host, known.state))
		if on && known.state.Status == Outdated {
			// The menu used to read the hook again after opting in. Now that
			// the answer arrives as an event, the service itself makes that one
			// fresh check; automatic installation still follows only Outdated.
			s.runCodexHookCheck(host)
		}
	}
	return nil
}

// withCodexHookAuto adds to got whether the host's hook is updated by itself
// and what came of doing so.
func (s *Service) withCodexHookAuto(host string, got State) State {
	if s.opts.CodexHookAuto == nil {
		return got
	}
	on, err := s.opts.CodexHookAuto.Enabled(host)
	if err != nil {
		got.AutoSettingsError = err.Error()
		return got
	}
	s.mu.Lock()
	auto := s.codexHookAuto[host]
	s.mu.Unlock()
	got.AutoUpdate, got.AutoUpdated, got.AutoError = on, auto.updated, auto.err
	return got
}

// autoUpdateCodexHook updates the hook got describes when the host has it
// turned on, it shows Update, and this process has not tried already.
func (s *Service) autoUpdateCodexHook(
	ctx context.Context, host string, got State, token stateToken,
) (State, stateToken) {
	got = s.withCodexHookAuto(host, got)
	if !got.AutoUpdate || got.Status != Outdated {
		return got, token
	}
	s.mu.Lock()
	auto := s.codexHookAuto[host]
	if auto.tried {
		s.mu.Unlock()
		return got, token
	}
	auto.tried = true
	s.codexHookAuto[host] = auto
	s.mu.Unlock()

	updated, installToken, err := s.installCodexHook(ctx, host)
	if installToken.operation != 0 {
		token = installToken
	}
	reason := ""
	if err != nil {
		reason = err.Error()
		s.opts.Logf("codex hook: updating it by itself on %s failed: %s", hostName(host), sanitizeLogText(err.Error()))
	} else {
		got = updated
		s.opts.Logf("codex hook: updated it by itself on %s", hostName(host))
	}
	s.mu.Lock()
	auto = s.codexHookAuto[host]
	auto.updated, auto.err = err == nil, reason
	s.codexHookAuto[host] = auto
	s.mu.Unlock()
	return s.withCodexHookAuto(host, got), token
}

// forgetCodexHookAuto drops what came of updating host's hook by itself,
// once it has been updated by hand.
func (s *Service) forgetCodexHookAuto(host string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	auto := s.codexHookAuto[host]
	auto.updated, auto.err = false, ""
	s.codexHookAuto[host] = auto
}

// checkCodexHookAfterStart makes, in the background, the check after start
// on a host that has updating by itself turned on: once per host, after its
// first successful collection.
func (s *Service) checkCodexHookAfterStart(host string) {
	if s.opts.CodexHookAuto == nil {
		return
	}
	s.mu.Lock()
	auto := s.codexHookAuto[host]
	first := !auto.checked
	auto.checked = true
	s.codexHookAuto[host] = auto
	s.mu.Unlock()
	if !first {
		return
	}
	if on, err := s.opts.CodexHookAuto.Enabled(host); err != nil || !on {
		return
	}
	s.runCodexHookCheck(host)
}

// runCodexHookCheck makes one fresh hook check in the background, applies its
// automatic update decision, and remembers the materialized answer.
func (s *Service) runCodexHookCheck(host string) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.runs.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.runs.Done()
		got, token := s.checkCodexHook(s.ctx, host)
		got, token = s.autoUpdateCodexHook(s.ctx, host, got, token)
		s.noteState(CodexHookTool, hostpkg.Host(host), token, got)
	}()
}

func resolveRecordsWriteTarget(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	dest, err := os.Readlink(path)
	if err != nil {
		return path
	}
	if !filepath.IsAbs(dest) {
		dest = filepath.Join(filepath.Dir(path), dest)
	}
	return dest
}
