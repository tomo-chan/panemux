package hosttools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/stretchr/testify/require"
	"log"
	"os"
	"panemux/internal/host"
	"path/filepath"
	"testing"
)

type fakeTool struct {
	fail               error
	state              *State
	installState       *State
	checked, installed []host.Host
}

func (f *fakeTool) Check(_ context.Context, h host.Host) State {
	f.checked = append(f.checked, h)
	if f.state != nil {
		return *f.state
	}
	return State{Status: Missing}
}
func (f *fakeTool) Install(_ context.Context, h host.Host) (State, error) {
	f.installed = append(f.installed, h)
	if f.installState != nil {
		return *f.installState, f.fail
	}
	return State{Status: Installed}, f.fail
}

// A manual Install or Update that fails leaves its reason in the server log,
// not only in the host menu that asked (issue #537).
func TestServiceLogsAManualInstallFailure(t *testing.T) {
	for _, name := range []host.Host{host.Local, "build-box"} {
		var logs []string
		tool := &fakeTool{fail: errors.New("agmsg installer: exit status 7\ninstall.sh: denied")}
		s := New(Options{
			Hosts: func() []string { return []string{"build-box"} },
			Tools: map[ID]Tool{AgmsgTool: tool},
			Logf:  func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) },
		})
		_, err := s.Install(context.Background(), AgmsgTool, name)
		require.ErrorContains(t, err, "exit status 7")
		label := localHostLabel
		if name != host.Local {
			label = "build-box"
		}
		require.Equal(t, []string{"agmsg: install on " + label +
			` failed: "agmsg installer: exit status 7\ninstall.sh: denied"`}, logs)
		tool.fail = nil
		for _, status := range []Status{Unknown, Invalid} {
			tool.installState = &State{Status: status, Error: "probe failed\nforged line"}
			logs = nil
			_, err = s.Install(context.Background(), AgmsgTool, name)
			require.NoError(t, err)
			require.Equal(t, []string{"agmsg: post-install check on " + label +
				` returned ` + string(status) + `: "probe failed\nforged line"`}, logs)
		}
		tool.installState = nil
		logs = nil
		_, err = s.Install(context.Background(), AgmsgTool, name)
		require.NoError(t, err)
		require.Empty(t, logs, "a success logs nothing")
		_, err = s.Install(context.Background(), AgmsgTool, "unknown")
		require.ErrorIs(t, err, ErrUnknownHost)
		require.Empty(t, logs, "a request for an unknown host is the caller's error")
		s.Close()
	}
}

func TestServiceRoutesToolsAndValidatesHosts(t *testing.T) {
	first, second := &fakeTool{}, &fakeTool{}
	hosts := []string{"build-box"}
	s := New(Options{Hosts: func() []string { return hosts }, Tools: map[ID]Tool{"first": first, "second": second}})
	defer s.Close()
	s.AfterCollection(host.Local) // A registry without the Codex adapter has no background hook check.
	got, err := s.Check(context.Background(), "first", host.Local)
	require.NoError(t, err)
	require.Equal(t, Missing, got.Status)
	got, err = s.Install(context.Background(), "second", host.Host("build-box"))
	require.NoError(t, err)
	require.Equal(t, Installed, got.Status)
	require.Equal(t, []host.Host{host.Local}, first.checked)
	require.Equal(t, []host.Host{host.Host("build-box")}, second.installed)
	require.Empty(t, first.installed)
	require.Empty(t, second.checked)
	for _, operation := range []func() (State, error){
		func() (State, error) { return s.Check(context.Background(), "first", "unknown") },
		func() (State, error) { return s.Install(context.Background(), "first", "unknown") },
	} {
		_, err = operation()
		require.ErrorIs(t, err, ErrUnknownHost)
	}
	hosts = nil
	_, err = s.Check(context.Background(), "first", "build-box")
	require.ErrorIs(t, err, ErrUnknownHost)
	_, err = s.Check(context.Background(), "unknown", host.Local)
	require.ErrorIs(t, err, ErrUnknownTool)
	_, err = s.Install(context.Background(), "unknown", host.Local)
	require.ErrorIs(t, err, ErrUnknownTool)
	second.fail = errors.New("write failed")
	_, err = s.Install(context.Background(), "second", host.Local)
	require.ErrorIs(t, err, second.fail)
}

func TestAfterCollectionChecksOnceAndDoesNotInstallMissing(t *testing.T) {
	tool := &fakeTool{}
	store := NewCodexHookAutoStore(filepath.Join(t.TempDir(), "codex-hook.json"))
	require.NoError(t, store.Set("", true))
	s := New(Options{Tools: map[ID]Tool{CodexHookTool: tool}, CodexHookAuto: store})
	defer s.Close()
	s.AfterCollection(host.Local)
	s.Wait()
	s.AfterCollection(host.Local)
	s.Wait()
	require.Equal(t, []host.Host{host.Local}, tool.checked)
	require.Empty(t, tool.installed)
}

type blockingTool struct{ started chan struct{} }

func (f blockingTool) Check(ctx context.Context, _ host.Host) State {
	close(f.started)
	<-ctx.Done()
	return State{Status: Unknown, Error: ctx.Err().Error()}
}
func (f blockingTool) Install(context.Context, host.Host) (State, error) { panic("unexpected install") }
func TestCloseCancelsAndJoinsBackgroundToolCheck(t *testing.T) {
	tool := blockingTool{started: make(chan struct{})}
	store := NewCodexHookAutoStore(filepath.Join(t.TempDir(), "codex-hook.json"))
	require.NoError(t, store.Set("", true))
	s := New(Options{Tools: map[ID]Tool{CodexHookTool: tool}, CodexHookAuto: store})
	s.AfterCollection(host.Local)
	<-tool.started
	s.Close()
	s.AfterCollection("other")
	s.Close()
}

func TestCodexHookAutoStoreWritesThroughSymlinks(t *testing.T) {
	for _, relative := range []bool{false, true} {
		for _, exists := range []bool{false, true} {
			t.Run(fmt.Sprintf("relative=%t/exists=%t", relative, exists), func(t *testing.T) {
				dir := t.TempDir()
				target := filepath.Join(dir, "settings.json")
				link := filepath.Join(dir, "codex-hook.json")
				if exists {
					require.NoError(t, os.WriteFile(target, []byte(`{"version":1,"auto_update":[]}`), 0600))
				}
				dest := target
				if relative {
					dest = "settings.json"
				}
				require.NoError(t, os.Symlink(dest, link))
				require.NoError(t, NewCodexHookAutoStore(link).Set("build-box", true))
				got, err := os.Readlink(link)
				require.NoError(t, err)
				require.Equal(t, dest, got)
				on, err := NewCodexHookAutoStore(target).Enabled("build-box")
				require.NoError(t, err)
				require.True(t, on)
			})
		}
	}
}

func TestAfterCollectionWithoutSettingsOrAfterCloseDoesNotCheck(t *testing.T) {
	store := NewCodexHookAutoStore(filepath.Join(t.TempDir(), "codex-hook.json"))
	require.NoError(t, store.Set("", true))
	for _, closed := range []bool{false, true} {
		tool := &fakeTool{}
		options := Options{Tools: map[ID]Tool{CodexHookTool: tool}}
		if closed {
			options.CodexHookAuto = store
		}
		s := New(options)
		if closed {
			s.Close()
		}
		s.AfterCollection(host.Local)
		s.Wait()
		s.Close()
		require.Empty(t, tool.checked)
		_, err := s.Check(context.Background(), CodexHookTool, "unknown")
		require.ErrorIs(t, err, ErrUnknownHost)
	}
}

// Management owns these transitions; run them against a tool port fake so
// package-scoped mutation checks verify the owner rather than an adapter.
func TestServiceCodexAutomaticUpdateAndManualReset(t *testing.T) {
	for _, name := range []host.Host{host.Local, "build-box"} {
		for _, fails := range []bool{false, true} {
			for _, defaultLog := range []bool{false, true} {
				t.Run(fmt.Sprintf("host=%q/fails=%t/defaultLog=%t", name, fails, defaultLog), func(t *testing.T) {
					tool := &fakeTool{state: &State{Status: Outdated}}
					if fails {
						tool.fail = errors.New("write refused")
					}
					var logs bytes.Buffer
					options := Options{
						Hosts:         func() []string { return []string{"build-box"} },
						Tools:         map[ID]Tool{CodexHookTool: tool},
						CodexHookAuto: NewCodexHookAutoStore(filepath.Join(t.TempDir(), "codex-hook.json")),
					}
					if defaultLog {
						writer := log.Writer()
						log.SetOutput(&logs)
						defer log.SetOutput(writer)
					} else {
						options.Logf = func(format string, args ...any) { fmt.Fprintf(&logs, format, args...) }
					}
					service := New(options)
					defer service.Close()
					require.NoError(t, service.SetCodexHookAuto(string(name), true))
					got, err := service.Check(context.Background(), CodexHookTool, name)
					require.NoError(t, err)
					require.True(t, got.AutoUpdate)
					require.Equal(t, !fails, got.AutoUpdated)
					if fails {
						require.Equal(t, Outdated, got.Status)
						require.Equal(t, "write refused", got.AutoError)
						require.Contains(t, logs.String(), `failed: "write refused"`)
					} else {
						require.Equal(t, Installed, got.Status)
						require.Empty(t, got.AutoError)
						require.Contains(t, logs.String(), "updated it by itself")
					}
					label := string(name)
					if name == host.Local {
						label = localHostLabel
					}
					require.Contains(t, logs.String(), "on "+label)
					require.Equal(t, []host.Host{name}, tool.installed)
					_, err = service.Check(context.Background(), CodexHookTool, name)
					require.NoError(t, err)
					require.Len(t, tool.installed, 1, "only one automatic attempt per process")
					tool.fail = nil
					manual, err := service.Install(context.Background(), CodexHookTool, name)
					require.NoError(t, err)
					require.Equal(t, State{Status: Installed, AutoUpdate: true}, manual, "manual install clears either outcome")
					again, err := service.Check(context.Background(), CodexHookTool, name)
					require.NoError(t, err)
					require.Empty(t, again.AutoError)
					require.False(t, again.AutoUpdated)
					require.Len(t, tool.installed, 2, "manual install does not re-enable automatic retries")
				})
			}
		}
	}
}

func TestServiceCodexAutoSettingsErrors(t *testing.T) {
	service := New(Options{})
	defer service.Close()
	require.ErrorIs(t, service.SetCodexHookAuto("unknown", true), ErrUnknownHost)
	require.EqualError(t, service.SetCodexHookAuto("", true), "codex hook settings are not kept")
	path := filepath.Join(t.TempDir(), "codex-hook.json")
	require.NoError(t, os.WriteFile(path, []byte("{"), 0o600))
	tool := &fakeTool{state: &State{Status: Outdated}}
	broken := New(Options{Tools: map[ID]Tool{CodexHookTool: tool}, CodexHookAuto: NewCodexHookAutoStore(path)})
	defer broken.Close()
	require.ErrorContains(t, broken.SetCodexHookAuto("", true), "parsing codex hook settings file")
	got, err := broken.Check(context.Background(), CodexHookTool, host.Local)
	require.NoError(t, err)
	require.Contains(t, got.AutoSettingsError, "parsing codex hook settings file")
	require.Empty(t, tool.installed)
}

func TestServiceReportsChangedToolStates(t *testing.T) {
	tool := &fakeTool{}
	var changes []Change
	s := New(Options{
		Tools:   map[ID]Tool{AgmsgTool: tool},
		Changed: func(change Change) { changes = append(changes, change) },
	})
	defer s.Close()

	got, err := s.Check(context.Background(), AgmsgTool, host.Local)
	require.NoError(t, err)
	require.Equal(t, Missing, got.Status)
	require.Equal(t, []Change{{ID: AgmsgTool, Host: host.Local}}, changes)
	known, revision, ok := s.KnownState(AgmsgTool, host.Local)
	require.True(t, ok)
	require.Equal(t, State{Status: Missing}, known)
	require.Zero(t, revision)

	_, err = s.Check(context.Background(), AgmsgTool, host.Local)
	require.NoError(t, err)
	require.Len(t, changes, 1, "a repeated answer is not another change")

	tool.installState = &State{Status: Installed, Version: "1.2.3"}
	got, err = s.Install(context.Background(), AgmsgTool, host.Local)
	require.NoError(t, err)
	require.Equal(t, Installed, got.Status)
	require.Len(t, changes, 2)
	known, revision, ok = s.KnownState(AgmsgTool, host.Local)
	require.True(t, ok)
	require.Equal(t, State{Status: Installed, Version: "1.2.3"}, known)
	require.Equal(t, uint64(1), revision)

	tool.fail = errors.New("write refused")
	tool.installState = nil
	_, err = s.Install(context.Background(), AgmsgTool, host.Local)
	require.Error(t, err)
	require.Len(t, changes, 3)
	known, revision, ok = s.KnownState(AgmsgTool, host.Local)
	require.True(t, ok)
	require.Equal(t, Unknown, known.Status)
	require.Contains(t, known.Error, "write refused")
	require.Equal(t, uint64(2), revision)
}

func TestSetCodexHookAutoReportsTheChangedCachedState(t *testing.T) {
	tool := &fakeTool{}
	var changes []Change
	s := New(Options{
		Tools:         map[ID]Tool{CodexHookTool: tool},
		CodexHookAuto: NewCodexHookAutoStore(filepath.Join(t.TempDir(), "codex-hook.json")),
		Changed:       func(change Change) { changes = append(changes, change) },
	})
	defer s.Close()

	_, err := s.Check(context.Background(), CodexHookTool, host.Local)
	require.NoError(t, err)
	require.Len(t, changes, 1)
	require.NoError(t, s.SetCodexHookAuto("", true))
	require.Len(t, changes, 2)
	known, _, ok := s.KnownState(CodexHookTool, host.Local)
	require.True(t, ok)
	require.Equal(t, State{Status: Missing, AutoUpdate: true}, known)
}

func TestRefreshGlobalAutoReportsChangedCachedStates(t *testing.T) {
	tool := &fakeTool{}
	enabled := false
	var changes []Change
	s := New(Options{
		Hosts:      func() []string { return []string{"build-box"} },
		Tools:      map[ID]Tool{AgmsgTool: tool},
		GlobalAuto: map[ID]func() bool{AgmsgTool: func() bool { return enabled }},
		Changed:    func(change Change) { changes = append(changes, change) },
	})
	defer s.Close()

	for _, target := range []host.Host{host.Local, "build-box"} {
		_, err := s.Check(context.Background(), AgmsgTool, target)
		require.NoError(t, err)
	}
	enabled = true
	s.RefreshGlobalAuto(AgmsgTool)

	require.Len(t, changes, 4, "the first checks and both setting changes are reported")
	seen := map[host.Host]bool{}
	for _, target := range []host.Host{host.Local, "build-box"} {
		known, _, ok := s.KnownState(AgmsgTool, target)
		require.True(t, ok)
		require.True(t, known.AutoUpdate)
		seen[target] = true
	}
	require.Len(t, seen, 2)
}

func TestAutomaticUpdateReportsTheFinishedToolState(t *testing.T) {
	tool := &globalAutoTool{states: map[host.Host]State{host.Local: {Status: Outdated}}}
	var changes []Change
	s := New(Options{
		Tools:      map[ID]Tool{AgmsgTool: tool},
		GlobalAuto: map[ID]func() bool{AgmsgTool: func() bool { return true }},
		Changed:    func(change Change) { changes = append(changes, change) },
	})
	defer s.Close()

	s.StartAutoUpdates(AgmsgTool)
	s.Wait()

	require.NotEmpty(t, changes)
	known, revision, ok := s.KnownState(AgmsgTool, host.Local)
	require.True(t, ok)
	require.Equal(t, uint64(1), revision)
	require.Equal(t, Installed, known.Status)
	require.True(t, known.AutoUpdate)
	require.True(t, known.AutoUpdated)
	require.Empty(t, known.AutoError)
}

func TestCollectionHookCheckReportsTheFinishedToolState(t *testing.T) {
	tool := &fakeTool{}
	store := NewCodexHookAutoStore(filepath.Join(t.TempDir(), "codex-hook.json"))
	require.NoError(t, store.Set("", true))
	var changes []Change
	s := New(Options{
		Tools:         map[ID]Tool{CodexHookTool: tool},
		CodexHookAuto: store,
		Changed:       func(change Change) { changes = append(changes, change) },
	})
	defer s.Close()

	s.AfterCollection(host.Local)
	s.Wait()

	require.Equal(t, []Change{{ID: CodexHookTool, Host: host.Local}}, changes)
	known, _, ok := s.KnownState(CodexHookTool, host.Local)
	require.True(t, ok)
	require.Equal(t, State{Status: Missing, AutoUpdate: true}, known)
}

func TestForgetHostDropsOnlyThatHostsKnownToolStates(t *testing.T) {
	tool := &fakeTool{}
	s := New(Options{
		Hosts: func() []string { return []string{"build-box"} },
		Tools: map[ID]Tool{AgmsgTool: tool},
	})
	defer s.Close()
	for _, target := range []host.Host{host.Local, "build-box"} {
		_, err := s.Check(context.Background(), AgmsgTool, target)
		require.NoError(t, err)
	}

	s.ForgetHost("build-box")

	_, _, ok := s.KnownState(AgmsgTool, "build-box")
	require.False(t, ok)
	_, _, ok = s.KnownState(AgmsgTool, host.Local)
	require.True(t, ok)
}

type enableManagedAgent struct {
	err error
}

func (*enableManagedAgent) Check(context.Context, host.Host) State { return State{Status: Installed} }
func (*enableManagedAgent) Install(context.Context, host.Host) (State, error) {
	return State{Status: Installed}, nil
}
func (a *enableManagedAgent) Enable(context.Context, host.Host) (State, error) {
	return State{Status: Installed}, a.err
}

func TestEnableAgentKnownStateCarriesTheCompletedRevision(t *testing.T) {
	agent := &enableManagedAgent{}
	var changes []Change
	s := New(Options{
		Tools:   map[ID]Tool{AgentTool: agent},
		Changed: func(change Change) { changes = append(changes, change) },
	})
	defer s.Close()

	_, err := s.Check(context.Background(), AgentTool, host.Local)
	require.NoError(t, err)
	_, err = s.EnableAgent(context.Background(), host.Local)
	require.NoError(t, err)

	require.Len(t, changes, 2, "a repeated installed state still changes when its installer revision does")
	known, revision, ok := s.KnownState(AgentTool, host.Local)
	require.True(t, ok)
	require.Equal(t, State{Status: Installed}, known)
	require.Equal(t, uint64(1), revision)
}

func TestSetCodexHookAutoRechecksAnOutdatedCachedHook(t *testing.T) {
	tool := &globalAutoTool{states: map[host.Host]State{host.Local: {Status: Outdated}}}
	store := NewCodexHookAutoStore(filepath.Join(t.TempDir(), "codex-hook.json"))
	s := New(Options{
		Tools:         map[ID]Tool{CodexHookTool: tool},
		CodexHookAuto: store,
	})
	defer s.Close()

	_, err := s.Check(context.Background(), CodexHookTool, host.Local)
	require.NoError(t, err)
	require.NoError(t, s.SetCodexHookAuto("", true))
	s.Wait()

	require.Equal(t, []host.Host{host.Local}, tool.installs)
	known, _, ok := s.KnownState(CodexHookTool, host.Local)
	require.True(t, ok)
	require.Equal(t, Installed, known.Status)
	require.True(t, known.AutoUpdate)
	require.True(t, known.AutoUpdated)
}
