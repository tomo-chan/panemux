package hostlink

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/agent"
	"panemux/internal/hostexec"
)

type observerClock struct {
	now time.Time
	mu  sync.Mutex
}

func (c *observerClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *observerClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// probeRunner answers probe scripts and counts them. block, when set, holds
// each probe until it is closed or the probe's context ends.
type probeRunner struct {
	probeErr error
	block    chan struct{}
	probe    []byte
	mu       sync.Mutex
	probes   int
}

func (r *probeRunner) run(ctx context.Context, script string) ([]byte, error) {
	if !strings.Contains(script, probeHeader) {
		return nil, errors.New("unexpected collection script")
	}
	r.mu.Lock()
	r.probes++
	block := r.block
	r.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return nil, r.probeErr
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.probe, r.probeErr
}

func (r *probeRunner) probeCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.probes
}

func (r *probeRunner) setProbe(out []byte, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.probe, r.probeErr = out, err
}

func (r *probeRunner) setBlock(block chan struct{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.block = block
}

func newProbeObserver(t *testing.T, runner *probeRunner, clk *observerClock) (*Observer, *hostexec.Pool) {
	t.Helper()
	pool := hostexec.New(hostexec.Options{RunLocal: runner.run})
	now := func() time.Time { return time.Now() }
	if clk != nil {
		now = clk.Now
	}
	observer := New(Options{Execution: pool, Registrations: agent.Registrations(), Now: now})
	t.Cleanup(func() {
		observer.Close()
		pool.Close()
	})
	return observer, pool
}

func probeAnswerFor(ids []string, missing ...string) []byte {
	leftOut := map[string]bool{}
	for _, id := range missing {
		leftOut[id] = true
	}
	lines := []string{probeHeader}
	for _, id := range ids {
		answer := probeFound
		if leftOut[id] {
			answer = probeMissing
		}
		lines = append(lines, "cli "+id+" "+answer)
	}
	lines = append(lines, probeEnd)
	return []byte(strings.Join(lines, "\n") + "\n")
}

func TestObserverProbeIsCachedForFiveMinutesWhetherItFailsOrAnswers(t *testing.T) {
	clk := &observerClock{now: time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)}
	runner := &probeRunner{probeErr: errors.New("exit 1")}
	observer, _ := newProbeObserver(t, runner, clk)

	observer.StartProbe("")
	observer.probeRuns.Wait()
	assert.Equal(t, 1, runner.probeCount())
	first := observer.CLIProbe("")
	require.True(t, first.Current)
	assert.Contains(t, first.Error, "exit 1")

	runner.setProbe(probeAnswerFor(observer.probeAgents), nil)
	clk.advance(probeTTL - time.Second)
	observer.StartProbe("")
	observer.probeRuns.Wait()
	assert.Equal(t, 1, runner.probeCount(), "a failure is cached too")
	assert.Equal(t, first, observer.CLIProbe(""))

	clk.advance(time.Second)
	observer.StartProbe("")
	observer.probeRuns.Wait()
	assert.Equal(t, 2, runner.probeCount())
	answered := observer.CLIProbe("")
	require.True(t, answered.Current)
	assert.Empty(t, answered.Error)
	for _, id := range observer.probeAgents {
		assert.True(t, answered.Found[id], id)
	}
}

func TestObserverReprobeSkipsTheCacheAge(t *testing.T) {
	clk := &observerClock{now: time.Now()}
	runner := &probeRunner{}
	observer, _ := newProbeObserver(t, runner, clk)
	runner.setProbe(probeAnswerFor(observer.probeAgents), nil)

	observer.StartProbe("")
	observer.probeRuns.Wait()
	observer.Reprobe("")
	observer.probeRuns.Wait()
	assert.Equal(t, 2, runner.probeCount())
}

func TestObserverProbeDoesNotHoldUpItsCallerAndRunsOncePerHost(t *testing.T) {
	runner := &probeRunner{block: make(chan struct{})}
	observer, _ := newProbeObserver(t, runner, nil)
	runner.setProbe(probeAnswerFor(observer.probeAgents), nil)

	start := time.Now()
	observer.StartProbe("")
	assert.Less(t, time.Since(start), probeTimeout, "the probe is asynchronous")
	require.Eventually(t, func() bool { return runner.probeCount() == 1 }, time.Second, time.Millisecond)
	observer.StartProbe("")
	assert.Equal(t, 1, runner.probeCount(), "one probe in flight per host")
	assert.False(t, observer.CLIProbe("").Current)

	close(runner.block)
	observer.probeRuns.Wait()
	assert.True(t, observer.CLIProbe("").Current)
}

func TestObserverCloseAbandonsAProbeInFlight(t *testing.T) {
	runner := &probeRunner{probeErr: errors.New("signal: killed"), block: make(chan struct{})}
	pool := hostexec.New(hostexec.Options{RunLocal: runner.run})
	observer := New(Options{Execution: pool, Registrations: agent.Registrations()})
	defer pool.Close()
	runner.setProbe(probeAnswerFor(observer.probeAgents), nil)

	observer.StartProbe("")
	require.Eventually(t, func() bool { return runner.probeCount() == 1 }, time.Second, time.Millisecond)
	observer.Close()
	assert.False(t, observer.CLIProbe("").Current, "a probe cut short is not kept")
}

func TestObserverAStaleResultIsReportedUntilTheNextProbeAnswers(t *testing.T) {
	clk := &observerClock{now: time.Now()}
	runner := &probeRunner{}
	observer, _ := newProbeObserver(t, runner, clk)
	runner.setProbe(probeAnswerFor(observer.probeAgents), nil)
	observer.StartProbe("")
	observer.probeRuns.Wait()
	require.True(t, observer.CLIProbe("").Found[observer.probeAgents[0]])

	runner.setProbe(probeAnswerFor(observer.probeAgents, observer.probeAgents[0]), nil)
	block := make(chan struct{})
	runner.setBlock(block)
	clk.advance(probeTTL)
	observer.StartProbe("")
	require.Eventually(t, func() bool { return runner.probeCount() == 2 }, time.Second, time.Millisecond)
	assert.True(t, observer.CLIProbe("").Found[observer.probeAgents[0]], "the previous answer meanwhile")

	close(block)
	observer.probeRuns.Wait()
	assert.False(t, observer.CLIProbe("").Found[observer.probeAgents[0]])
}

func TestObserverProbeTimeoutHasItsOwnBudget(t *testing.T) {
	runner := &probeRunner{probeErr: errors.New("signal: killed"), block: make(chan struct{})}
	pool := hostexec.New(hostexec.Options{RunLocal: runner.run})
	observer := New(Options{
		Execution: pool, Registrations: agent.Registrations(), ProbeTimeout: 20 * time.Millisecond,
	})
	defer func() {
		observer.Close()
		pool.Close()
	}()

	observer.StartProbe("")
	observer.probeRuns.Wait()
	result := observer.CLIProbe("")
	require.True(t, result.Current)
	assert.Equal(t, "agent probe did not answer within 20ms", result.Error)
}

func TestObserverProbeReportsOnlyChangedAnswers(t *testing.T) {
	runner := &probeRunner{}
	pool := hostexec.New(hostexec.Options{RunLocal: runner.run})
	var reported []string
	observer := New(Options{
		Execution: pool, Registrations: agent.Registrations(),
		ProbeChanged: func(host string) { reported = append(reported, host) },
	})
	defer func() {
		observer.Close()
		pool.Close()
	}()
	runner.setProbe(probeAnswerFor(observer.probeAgents), nil)

	observer.StartProbe("")
	observer.probeRuns.Wait()
	assert.Equal(t, []string{""}, reported)

	observer.Reprobe("")
	observer.probeRuns.Wait()
	assert.Equal(t, []string{""}, reported, "the same answer again changes nothing")

	runner.setProbe(probeAnswerFor(observer.probeAgents, observer.probeAgents[0]), nil)
	observer.Reprobe("")
	observer.probeRuns.Wait()
	assert.Equal(t, []string{"", ""}, reported)
}

func TestObserverRetainHostsDropsOnlyRemoteProbeState(t *testing.T) {
	runner := &probeRunner{}
	observer, pool := newProbeObserver(t, runner, nil)
	runner.setProbe(probeAnswerFor(observer.probeAgents), nil)
	observer.StartProbe("")
	observer.probeRuns.Wait()
	require.True(t, observer.CLIProbe("").Current)

	conn := &probeTestConn{output: probeAnswerFor(observer.probeAgents)}
	remotePool := hostexec.New(hostexec.Options{
		Hosts: func() []string { return []string{"dev"} },
		Dial:  func(string) (hostexec.Conn, error) { return conn, nil },
	})
	defer remotePool.Close()
	remoteObserver := New(Options{Execution: remotePool, Registrations: agent.Registrations()})
	defer remoteObserver.Close()
	_, err := remotePool.Connect(context.Background(), "dev")
	require.NoError(t, err)
	remoteObserver.StartProbe("dev")
	remoteObserver.probeRuns.Wait()
	require.True(t, remoteObserver.CLIProbe("dev").Current)

	remoteObserver.RetainHosts(nil)
	assert.False(t, remoteObserver.CLIProbe("dev").Current)
	assert.True(t, observer.CLIProbe("").Current, "the panemux host is not dropped")
	_ = pool
}

// Removing a host from observation invalidates a probe that is already
// running, even when the host is re-added before that probe finishes.
func TestObserverRetainHostsDiscardsAProbeStartedBeforeRemovalAfterReadd(t *testing.T) {
	hosts := []string{"dev"}
	conn := &probeTestConn{block: make(chan struct{})}
	pool := hostexec.New(hostexec.Options{
		Hosts: func() []string { return hosts },
		Dial:  func(string) (hostexec.Conn, error) { return conn, nil },
	})
	defer pool.Close()
	observer := New(Options{Execution: pool, Registrations: agent.Registrations()})
	defer observer.Close()
	conn.output = probeAllFound(observer.probeAgents)

	observer.RetainHosts([]string{"dev"})
	_, err := pool.Connect(context.Background(), "dev")
	require.NoError(t, err)
	observer.StartProbe("dev")
	require.Eventually(t, func() bool { return conn.runCount() == 1 }, time.Second, time.Millisecond)

	hosts = nil
	observer.RetainHosts(nil)
	pool.Retain(nil)
	hosts = []string{"dev"}
	observer.RetainHosts(hosts)

	close(conn.block)
	observer.probeRuns.Wait()
	assert.False(t, observer.CLIProbe("dev").Current,
		"a probe started before the host was removed must not write after the host is re-added")
}

// A probe already running in the host's current generation is the one probe
// that generation gets: another trigger does not start a duplicate beside it.
func TestObserverProbeInCurrentGenerationDoesNotStartAgain(t *testing.T) {
	conn := &probeTestConn{block: make(chan struct{})}
	pool := hostexec.New(hostexec.Options{
		Hosts: func() []string { return []string{"dev"} },
		Dial:  func(string) (hostexec.Conn, error) { return conn, nil },
	})
	defer pool.Close()
	observer := New(Options{Execution: pool, Registrations: agent.Registrations()})
	defer observer.Close()
	conn.output = probeAllFound(observer.probeAgents)

	_, err := pool.Connect(context.Background(), "dev")
	require.NoError(t, err)
	observer.StartProbe("dev")
	require.Eventually(t, func() bool { return conn.runCount() == 1 }, time.Second, time.Millisecond)

	observer.StartProbe("dev")
	time.Sleep(20 * time.Millisecond)
	assert.Equal(t, 1, conn.runCount(), "one probe in flight per host and generation")

	close(conn.block)
	observer.probeRuns.Wait()
}

// Clearing the host's probe advances its generation, so the old probe still
// running does not keep the next collection's probe from starting.
func TestObserverClearProbeStartsANewGenerationBesideTheOldProbe(t *testing.T) {
	conn := &probeTestConn{block: make(chan struct{})}
	pool := hostexec.New(hostexec.Options{
		Hosts: func() []string { return []string{"dev"} },
		Dial:  func(string) (hostexec.Conn, error) { return conn, nil },
	})
	defer pool.Close()
	observer := New(Options{Execution: pool, Registrations: agent.Registrations()})
	defer observer.Close()
	conn.output = probeAllFound(observer.probeAgents)

	_, err := pool.Connect(context.Background(), "dev")
	require.NoError(t, err)
	observer.StartProbe("dev")
	require.Eventually(t, func() bool { return conn.runCount() == 1 }, time.Second, time.Millisecond)

	observer.ClearProbe("dev")
	observer.StartProbe("dev")
	require.Eventually(t, func() bool { return conn.runCount() == 2 }, time.Second, time.Millisecond,
		"a probe of the new generation starts beside the old one")

	close(conn.block)
	observer.probeRuns.Wait()
	assert.True(t, observer.CLIProbe("dev").Current)
}

func TestObserverProbeFailureTextIsBoundedAndPrintable(t *testing.T) {
	line := "bad\x07" + strings.Repeat("x", maxFormatExample*2)
	_, err := parseProbeOutput([]byte(probeHeader+"\n"+line+"\n"+probeEnd+"\n"), []string{"claude"})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "\x07")
	assert.LessOrEqual(t, len([]rune(err.Error())), 200)
	assert.Contains(t, fmt.Sprint(err), "agent probe printed")
}

func TestNewRequiresAnExecutionPool(t *testing.T) {
	assert.Panics(t, func() {
		New(Options{Registrations: agent.Registrations()})
	})
}

func TestNewRequiresAgentRegistrations(t *testing.T) {
	pool := hostexec.New(hostexec.Options{})
	defer pool.Close()
	assert.Panics(t, func() {
		New(Options{Execution: pool})
	})
}

// A probe answer belongs to the configured host rather than to the
// connection it ran over: reconnecting keeps it fresh within its TTL and
// does not report the same answer again. A forced reprobe runs over the
// replacement connection.
func TestObserverProbeAnswerSurvivesConnectionReplacement(t *testing.T) {
	var first, second *probeTestConn
	dialed := 0
	pool := hostexec.New(hostexec.Options{
		Hosts: func() []string { return []string{"dev"} },
		Dial: func(string) (hostexec.Conn, error) {
			dialed++
			if dialed == 1 {
				return first, nil
			}
			return second, nil
		},
	})
	var reported []string
	observer := New(Options{
		Execution: pool, Registrations: agent.Registrations(),
		ProbeChanged: func(host string) { reported = append(reported, host) },
	})
	defer func() {
		observer.Close()
		pool.Close()
	}()
	answer := probeAnswerFor(observer.probeAgents)
	first = &probeTestConn{output: answer}
	second = &probeTestConn{output: answer}

	_, err := pool.Connect(context.Background(), "dev")
	require.NoError(t, err)
	observer.StartProbe("dev")
	observer.probeRuns.Wait()
	require.Equal(t, []string{"dev"}, reported)
	require.Equal(t, 1, first.runCount())

	require.NoError(t, pool.Reconnect("dev"))
	_, err = pool.Connect(context.Background(), "dev")
	require.NoError(t, err)
	kept := observer.CLIProbe("dev")
	require.True(t, kept.Current, "the configured host keeps the answer across reconnect")
	for _, id := range observer.probeAgents {
		assert.True(t, kept.Found[id], id)
	}

	observer.StartProbe("dev")
	observer.probeRuns.Wait()
	assert.Equal(t, 1, first.runCount())
	assert.Equal(t, 0, second.runCount(), "the fresh host answer is not probed again only because the connection changed")

	observer.Reprobe("dev")
	observer.probeRuns.Wait()
	assert.Equal(t, 1, second.runCount(), "a forced reprobe uses the current connection")
	assert.Equal(t, []string{"dev"}, reported, "the same answer is not published again")
}

// A probe already running when its connection is replaced still answers for
// the configured host when it completes.
func TestObserverProbeCompletingAfterConnectionReplacementIsKept(t *testing.T) {
	var first, second *probeTestConn
	dialed := 0
	pool := hostexec.New(hostexec.Options{
		Hosts: func() []string { return []string{"dev"} },
		Dial: func(string) (hostexec.Conn, error) {
			dialed++
			if dialed == 1 {
				return first, nil
			}
			return second, nil
		},
	})
	var reported []string
	observer := New(Options{
		Execution: pool, Registrations: agent.Registrations(),
		ProbeChanged: func(host string) { reported = append(reported, host) },
	})
	defer func() {
		observer.Close()
		pool.Close()
	}()
	answer := probeAnswerFor(observer.probeAgents)
	first = &probeTestConn{output: answer, block: make(chan struct{})}
	second = &probeTestConn{output: answer}

	_, err := pool.Connect(context.Background(), "dev")
	require.NoError(t, err)
	observer.StartProbe("dev")
	require.Eventually(t, func() bool { return first.runCount() == 1 }, time.Second, time.Millisecond)

	require.NoError(t, pool.Reconnect("dev"))
	_, err = pool.Connect(context.Background(), "dev")
	require.NoError(t, err)
	close(first.block)
	observer.probeRuns.Wait()

	assert.True(t, observer.CLIProbe("dev").Current)
	assert.Equal(t, []string{"dev"}, reported)
}

// A probe failure belongs to the configured host too. One already running
// when its connection is replaced is still the host's answer when it
// completes, so the replacement connection is not probed within the TTL.
func TestObserverProbeFailureCompletingAfterConnectionReplacementIsKept(t *testing.T) {
	var first, second *probeTestConn
	dialed := 0
	pool := hostexec.New(hostexec.Options{
		Hosts: func() []string { return []string{"dev"} },
		Dial: func(string) (hostexec.Conn, error) {
			dialed++
			if dialed == 1 {
				return first, nil
			}
			return second, nil
		},
	})
	observer := New(Options{Execution: pool, Registrations: agent.Registrations()})
	defer func() {
		observer.Close()
		pool.Close()
	}()
	answer := probeAnswerFor(observer.probeAgents)
	first = &probeTestConn{
		output: answer,
		err:    errors.New("connection closed"),
		block:  make(chan struct{}),
	}
	second = &probeTestConn{output: answer}

	_, err := pool.Connect(context.Background(), "dev")
	require.NoError(t, err)
	observer.StartProbe("dev")
	require.Eventually(t, func() bool { return first.runCount() == 1 }, time.Second, time.Millisecond)

	require.NoError(t, pool.Reconnect("dev"))
	_, err = pool.Connect(context.Background(), "dev")
	require.NoError(t, err)
	close(first.block)
	observer.probeRuns.Wait()

	failed := observer.CLIProbe("dev")
	require.True(t, failed.Current, "a probe failure answers for the configured host")
	assert.Contains(t, failed.Error, "connection closed")
	observer.StartProbe("dev")
	observer.probeRuns.Wait()
	assert.Equal(t, 0, second.runCount(), "the cached host failure suppresses probing the replacement")
}

// A cached probe failure survives connection replacement for its TTL, just
// as a successful answer does.
func TestObserverProbeFailureSurvivesConnectionReplacement(t *testing.T) {
	var first, second *probeTestConn
	dialed := 0
	pool := hostexec.New(hostexec.Options{
		Hosts: func() []string { return []string{"dev"} },
		Dial: func(string) (hostexec.Conn, error) {
			dialed++
			if dialed == 1 {
				return first, nil
			}
			return second, nil
		},
	})
	observer := New(Options{Execution: pool, Registrations: agent.Registrations()})
	defer func() {
		observer.Close()
		pool.Close()
	}()
	answer := probeAnswerFor(observer.probeAgents)
	first = &probeTestConn{output: answer, err: errors.New("connection closed")}
	second = &probeTestConn{output: answer}

	_, err := pool.Connect(context.Background(), "dev")
	require.NoError(t, err)
	observer.StartProbe("dev")
	observer.probeRuns.Wait()
	require.Equal(t, 1, first.runCount())
	failed := observer.CLIProbe("dev")
	require.True(t, failed.Current)
	assert.Contains(t, failed.Error, "connection closed")

	observer.StartProbe("dev")
	observer.probeRuns.Wait()
	assert.Equal(t, 1, first.runCount(), "the failure is cached within the TTL")

	require.NoError(t, pool.Reconnect("dev"))
	_, err = pool.Connect(context.Background(), "dev")
	require.NoError(t, err)
	observer.StartProbe("dev")
	observer.probeRuns.Wait()
	assert.Equal(t, 0, second.runCount(), "the replacement connection is not probed within the old answer's TTL")
	kept := observer.CLIProbe("dev")
	require.True(t, kept.Current)
	assert.Contains(t, kept.Error, "connection closed")
}

func TestObserverClearProbeDropsSuccessAndFailureAndProbesAgain(t *testing.T) {
	for name, tc := range map[string]struct{ err error }{
		"success": {err: nil},
		"failure": {err: errors.New("probe failed")},
	} {
		t.Run(name, func(t *testing.T) {
			runner := &probeRunner{probeErr: tc.err}
			observer, _ := newProbeObserver(t, runner, nil)
			if tc.err == nil {
				runner.setProbe(probeAnswerFor(observer.probeAgents), nil)
			}

			observer.StartProbe("")
			observer.probeRuns.Wait()
			require.True(t, observer.CLIProbe("").Current)

			observer.ClearProbe("")
			assert.False(t, observer.CLIProbe("").Current)
			observer.StartProbe("")
			observer.probeRuns.Wait()
			assert.Equal(t, 2, runner.probeCount())
			assert.True(t, observer.CLIProbe("").Current)
		})
	}
}

// Clearing a host's probe invalidates the generation a running probe
// started in: its answer is not written when it finishes afterwards.
func TestObserverClearProbeDiscardsAProbeStartedBeforeIt(t *testing.T) {
	runner := &probeRunner{block: make(chan struct{})}
	observer, _ := newProbeObserver(t, runner, nil)
	runner.setProbe(probeAnswerFor(observer.probeAgents), nil)

	observer.StartProbe("")
	require.Eventually(t, func() bool { return runner.probeCount() == 1 }, time.Second, time.Millisecond)
	observer.ClearProbe("")
	close(runner.block)
	observer.probeRuns.Wait()

	assert.False(t, observer.CLIProbe("").Current)
	observer.StartProbe("")
	observer.probeRuns.Wait()
	assert.Equal(t, 2, runner.probeCount())
	assert.True(t, observer.CLIProbe("").Current)
}
