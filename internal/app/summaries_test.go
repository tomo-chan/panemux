package app

import (
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"panemux/internal/agent"
	domainagent "panemux/internal/domain/agent"
)

// summaryHost is a fake panemux host for summary tests: its collection lists
// the given state files and logs, and the fetch script returns log.
type summaryHost struct {
	fetchErr error
	collect  []byte
	log      []byte
	fetches  []string
	mu       sync.Mutex
}

func (h *summaryHost) run(_ context.Context, script string) ([]byte, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if script == collectScript {
		return h.collect, nil
	}
	if script == probeScript {
		return nil, errors.New("this host is not probed")
	}
	h.fetches = append(h.fetches, script)
	return h.log, h.fetchErr
}

func (h *summaryHost) set(collect, log []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.collect, h.log = collect, log
}

func (h *summaryHost) fetchCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.fetches)
}

// hostCollection lists one live claude session per status given (pids from
// 10, session IDs "s<pid>") and a stopped session "stopped", each with a log
// of the given size.
func hostCollection(logSize int, statuses ...string) []byte {
	ls := []string{"::panemux-tasks v2", "::now 1000", "::section claude/state"}
	var ps, transcripts []string
	for i, status := range statuses {
		pid := strconv.Itoa(10 + i)
		ls = append(ls, "::file "+pid+".json",
			`{"pid":`+pid+`,"sessionId":"s`+pid+`","status":"`+status+`","statusUpdatedAt":999000}`)
		ps = append(ps, pid+" 1 claude")
		transcripts = append(transcripts, "990\ts"+pid+".jsonl\t\t"+strconv.Itoa(logSize))
	}
	transcripts = append(transcripts, "900\tstopped.jsonl\t\t"+strconv.Itoa(logSize))
	ls = append(ls, "::section ps")
	ls = append(ls, ps...)
	ls = append(ls, "::section tmux", "::section cwd", "::section claude/transcripts")
	ls = append(ls, transcripts...)
	ls = append(ls, "::end")
	return fullOutput(ls...)
}

func conversationLog(texts ...string) []byte {
	var body []string
	for i, text := range texts {
		if i%2 == 0 {
			body = append(body, userLine(text))
		} else {
			body = append(body, assistantLine(text))
		}
	}
	joined := strings.Join(body, "\n") + "\n"
	return transcriptOutput(len(joined), joined)
}

type fakeSummarizer struct {
	gate     chan struct{}
	err      error
	result   Summary
	excerpts []string
	running  int
	peak     int
	mu       sync.Mutex
}

func (f *fakeSummarizer) summarize(ctx context.Context, excerpt string) (Summary, error) {
	f.mu.Lock()
	f.excerpts = append(f.excerpts, excerpt)
	f.running++
	if f.running > f.peak {
		f.peak = f.running
	}
	gate := f.gate
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.running--
		f.mu.Unlock()
	}()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return Summary{}, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.result, f.err
}

func (f *fakeSummarizer) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.excerpts)
}

func (f *fakeSummarizer) set(result Summary, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.result, f.err = result, err
}

func newSummaryService(t *testing.T, host *summaryHost, summarizer *fakeSummarizer) *Service {
	t.Helper()
	svc := newTestService(testOptions{
		RunLocal:    host.run,
		Summarizers: map[agent.ID]SummarizeFunc{agent.Claude: summarizer.summarize},
		Now:         func() time.Time { return collectedAt },
	})
	t.Cleanup(svc.Close)
	return svc
}

// collectAndSummarize runs one dashboard poll: a collection, then the
// summaries for it, waiting for any summary it started.
func collectAndSummarize(svc *Service) (Snapshot, map[string]*SummaryView) {
	snap := svc.Collect(context.Background())
	svc.Summaries(snap.Tasks)
	svc.waitSummaries()
	return snap, svc.Summaries(snap.Tasks)
}

// A running task waiting for input or idle is summarized without being
// asked; the answer is kept.

func TestSummarizedUnasked(t *testing.T) {
	for state, want := range map[State]bool{
		domainagent.StateBusy: false, domainagent.StateWait: true, domainagent.StateIdle: true,
		domainagent.StateRun: false, domainagent.StateUnknown: false, domainagent.StateStop: false,
	} {
		assert.Equal(t, want, summarizedUnasked(state), state)
	}
}

func TestSummaries_WaitingAndIdleTasksAreSummarized(t *testing.T) {
	host := &summaryHost{}
	host.set(hostCollection(100, "waiting", "idle", "busy"), conversationLog("Fix the flaky test", "Found the race"))
	summarizer := &fakeSummarizer{
		result: Summary{Text: "Fixing a race.", Remaining: []string{"Run make check", "Update docs"}},
	}
	svc := newSummaryService(t, host, summarizer)

	_, views := collectAndSummarize(svc)

	assert.Equal(t, 2, summarizer.calls(), "the waiting and the idle task, not the busy one")
	assert.Equal(t, &SummaryView{
		State:        SummaryReady,
		Text:         "Fixing a race.",
		Remaining:    []string{"Run make check", "Update docs"},
		SummarizedAt: &collectedAt,
	}, views["local:claude:s10"])
	assert.NotNil(t, views["local:claude:s11"])
	assert.Nil(t, views["local:claude:s12"], "a busy task is not summarized")
	assert.Nil(t, views["local:claude:stopped"], "a stopped task is summarized only when asked")
	assert.Contains(t, summarizer.excerpts[0], "[user] Fix the flaky test")
}

func TestSummaries_AnswerWithNothingRemainingIsADoneCandidate(t *testing.T) {
	host := &summaryHost{}
	host.set(hostCollection(100, "idle"), conversationLog("Fix it", "Fixed and merged"))
	summarizer := &fakeSummarizer{result: Summary{Text: "Merged.", Remaining: []string{}}}
	svc := newSummaryService(t, host, summarizer)

	_, views := collectAndSummarize(svc)
	require.NotNil(t, views["local:claude:s10"])
	assert.True(t, views["local:claude:s10"].DoneCandidate)
	assert.Empty(t, views["local:claude:s10"].Remaining)
}

// A summary is reused while the log keeps its modification time and size;
// the 10-second poll does not summarize again.
func TestSummaries_AreReusedUntilTheLogChanges(t *testing.T) {
	host := &summaryHost{}
	host.set(hostCollection(100, "idle"), conversationLog("a"))
	summarizer := &fakeSummarizer{result: Summary{Text: "first", Remaining: []string{"x"}}}
	svc := newSummaryService(t, host, summarizer)

	collectAndSummarize(svc)
	collectAndSummarize(svc)
	assert.Equal(t, 1, summarizer.calls())
	assert.Equal(t, 1, host.fetchCount())

	host.set(hostCollection(200, "idle"), conversationLog("a", "b"))
	summarizer.set(Summary{Text: "second", Remaining: []string{"y"}}, nil)
	_, views := collectAndSummarize(svc)
	assert.Equal(t, 2, summarizer.calls(), "a log that grew is summarized again")
	assert.Equal(t, "second", views["local:claude:s10"].Text)
	assert.False(t, views["local:claude:s10"].Outdated)
}

// While a task works its log changes all the time. Its last summary is kept
// on screen, marked outdated, and it is not summarized again until it stops
// working.
func TestSummaries_ABusyTaskKeepsItsLastSummaryMarkedOutdated(t *testing.T) {
	host := &summaryHost{}
	host.set(hostCollection(100, "idle"), conversationLog("a"))
	summarizer := &fakeSummarizer{result: Summary{Text: "old", Remaining: []string{}}}
	svc := newSummaryService(t, host, summarizer)
	collectAndSummarize(svc)

	host.set(hostCollection(300, "busy"), conversationLog("a", "b"))
	_, views := collectAndSummarize(svc)
	assert.Equal(t, 1, summarizer.calls())
	view := views["local:claude:s10"]
	require.NotNil(t, view)
	assert.Equal(t, SummaryReady, view.State)
	assert.Equal(t, "old", view.Text)
	assert.True(t, view.Outdated)
	assert.False(t, view.DoneCandidate, "an outdated answer is not a done candidate")
}

// While a summary runs, the task reports pending, with the previous answer
// if there is one.
func TestSummaries_PendingWhileRunning(t *testing.T) {
	host := &summaryHost{}
	host.set(hostCollection(100, "idle"), conversationLog("a"))
	summarizer := &fakeSummarizer{result: Summary{Text: "old", Remaining: []string{"x"}}}
	svc := newSummaryService(t, host, summarizer)
	collectAndSummarize(svc)

	summarizer.gate = make(chan struct{})
	host.set(hostCollection(200, "idle"), conversationLog("a", "b"))
	snap := svc.Collect(context.Background())
	views := svc.Summaries(snap.Tasks)
	view := views["local:claude:s10"]
	require.NotNil(t, view)
	assert.Equal(t, SummaryPending, view.State)
	assert.Equal(t, "old", view.Text)
	assert.True(t, view.Outdated)

	views = svc.Summaries(snap.Tasks)
	assert.Equal(t, SummaryPending, views["local:claude:s10"].State, "a second poll does not start a second run")
	close(summarizer.gate)
	svc.waitSummaries()
	assert.Equal(t, 2, summarizer.calls())
}

// A failed summary is reported and not retried by the poll for the same
// log; asking for it again retries.
func TestSummaries_AFailureIsNotRetriedUntilAskedOrTheLogChanges(t *testing.T) {
	host := &summaryHost{}
	host.set(hostCollection(100, "idle"), conversationLog("a"))
	summarizer := &fakeSummarizer{err: errors.New("claude exited with status 1")}
	svc := newSummaryService(t, host, summarizer)

	_, views := collectAndSummarize(svc)
	assert.Equal(t, &SummaryView{State: SummaryFailed, Error: "claude exited with status 1"}, views["local:claude:s10"])
	collectAndSummarize(svc)
	assert.Equal(t, 1, summarizer.calls())

	summarizer.set(Summary{Text: "ok", Remaining: []string{"x"}}, nil)
	view, err := svc.RequestSummary("", "s10")
	require.NoError(t, err)
	assert.Equal(t, SummaryPending, view.State)
	svc.waitSummaries()
	_, views = collectAndSummarize(svc)
	assert.Equal(t, 2, summarizer.calls())
	assert.Equal(t, SummaryReady, views["local:claude:s10"].State)
}

// A log in which no message is understood is not sent to claude.
func TestSummaries_AnUnreadableLogIsNotSummarized(t *testing.T) {
	host := &summaryHost{}
	body := `{"kind":"a format this reading does not know"}` + "\n"
	host.set(hostCollection(100, "idle"), transcriptOutput(len(body), body))
	summarizer := &fakeSummarizer{}
	svc := newSummaryService(t, host, summarizer)

	_, views := collectAndSummarize(svc)
	assert.Zero(t, summarizer.calls())
	assert.Equal(t, &SummaryView{State: SummaryUnreadable}, views["local:claude:s10"])
}

func TestSummaries_AMissingOrBrokenLogIsAFailure(t *testing.T) {
	for name, log := range map[string][]byte{
		"missing": []byte("::panemux-transcript none\n"),
		"broken":  []byte("::panemux-transcript v1 99\nshort"),
	} {
		t.Run(name, func(t *testing.T) {
			host := &summaryHost{}
			host.set(hostCollection(100, "idle"), log)
			summarizer := &fakeSummarizer{}
			svc := newSummaryService(t, host, summarizer)

			_, views := collectAndSummarize(svc)
			assert.Zero(t, summarizer.calls())
			require.NotNil(t, views["local:claude:s10"])
			assert.Equal(t, SummaryFailed, views["local:claude:s10"].State)
			assert.NotEmpty(t, views["local:claude:s10"].Error)
		})
	}
}

// A stopped task is summarized when the dashboard asks — when it is
// selected — and only for a session the host lists.
func TestRequestSummary(t *testing.T) {
	host := &summaryHost{}
	host.set(hostCollection(100, "busy"), conversationLog("a"))
	summarizer := &fakeSummarizer{result: Summary{Text: "stopped work", Remaining: []string{"x"}}}
	svc := newSummaryService(t, host, summarizer)
	svc.Collect(context.Background())

	_, err := svc.RequestSummary("", "not-listed")
	require.ErrorIs(t, err, ErrNoSummaryTask)
	_, err = svc.RequestSummary("gpu-box", "stopped")
	require.ErrorIs(t, err, ErrNoSummaryTask)
	_, err = svc.RequestSummary("", "bad id!")
	require.ErrorIs(t, err, ErrInvalidSummary)

	view, err := svc.RequestSummary("", "stopped")
	require.NoError(t, err)
	assert.Equal(t, SummaryPending, view.State)
	svc.waitSummaries()
	view, err = svc.RequestSummary("", "stopped")
	require.NoError(t, err)
	assert.Equal(t, SummaryReady, view.State, "asking again for an unchanged log reuses the answer")
	assert.Equal(t, 1, summarizer.calls())

	// A busy task can be asked for too: asking is the operator's choice.
	_, err = svc.RequestSummary("", "s10")
	require.NoError(t, err)
	svc.waitSummaries()
	assert.Equal(t, 2, summarizer.calls())
}

// Asking for a summary of a log that has moved on answers pending with the
// text already shown: the dashboard replaces the task's summary with this
// answer, and the text stays on the card and searchable by the board's
// filter until the new summary arrives (issue #324).
//
//efficacy:exempt pins behavior #324's filter relies on; this branch does not change the server
func TestRequestSummary_KeepsTheShownTextWhilePending(t *testing.T) {
	host := &summaryHost{}
	host.set(hostCollection(100, "idle"), conversationLog("a"))
	summarizer := &fakeSummarizer{result: Summary{Text: "old", Remaining: []string{"x"}}}
	svc := newSummaryService(t, host, summarizer)
	collectAndSummarize(svc)

	summarizer.gate = make(chan struct{})
	host.set(hostCollection(200, "idle"), conversationLog("a", "b"))
	svc.Collect(context.Background())
	view, err := svc.RequestSummary("", "s10")
	require.NoError(t, err)
	assert.Equal(t, SummaryPending, view.State)
	assert.Equal(t, "old", view.Text)
	assert.True(t, view.Outdated)
	close(summarizer.gate)
	svc.waitSummaries()
}

// A session the collection listed without a log (older than the collected
// ones) cannot be summarized.
func TestRequestSummary_NeedsACollectedLog(t *testing.T) {
	host := &summaryHost{}
	host.set(fullOutput(
		"::panemux-tasks v2", "::now 1000", "::section claude/state",
		"::file 10.json", `{"pid":10,"sessionId":"s10","status":"idle"}`,
		"::section ps", "10 1 claude", "::section tmux", "::section cwd", "::section claude/transcripts", "::end",
	), conversationLog("a"))
	summarizer := &fakeSummarizer{}
	svc := newSummaryService(t, host, summarizer)
	snap := svc.Collect(context.Background())

	assert.Empty(t, svc.Summaries(snap.Tasks), "no log, no automatic summary")
	_, err := svc.RequestSummary("", "s10")
	assert.ErrorIs(t, err, ErrNoSummaryTask)
}

// At most summaryConcurrency summaries run at once; the rest wait, pending.
func TestSummaries_RunAtMostTwoAtOnce(t *testing.T) {
	host := &summaryHost{}
	host.set(hostCollection(100, "idle", "idle", "idle", "idle"), conversationLog("a"))
	summarizer := &fakeSummarizer{gate: make(chan struct{}), result: Summary{Text: "s", Remaining: []string{}}}
	svc := newSummaryService(t, host, summarizer)

	snap := svc.Collect(context.Background())
	views := svc.Summaries(snap.Tasks)
	for _, view := range views {
		assert.Equal(t, SummaryPending, view.State)
	}
	require.Eventually(t, func() bool { return summarizer.calls() == summaryConcurrency },
		5*time.Second, 10*time.Millisecond)
	close(summarizer.gate)
	svc.waitSummaries()
	assert.Equal(t, 4, summarizer.calls())
	assert.Equal(t, summaryConcurrency, summarizer.peak)
}

// An SSH host's log is read over its collection connection with the literal
// command `sh -s` and the fetch script on stdin.
func TestSummaries_ReadARemoteLogOverTheHostsConnection(t *testing.T) {
	conn := &scriptedConn{outputs: map[bool][]byte{
		true:  hostCollection(100, "idle"),
		false: conversationLog("remote work"),
	}}
	summarizer := &fakeSummarizer{result: Summary{Text: "remote", Remaining: []string{"x"}}}
	svc := newTestService(testOptions{
		Hosts:       func() []string { return []string{"gpu-box"} },
		Dial:        func(string) (Conn, error) { return conn, nil },
		RunLocal:    localOutput(minimalOutput("local"), nil),
		Summarizers: map[agent.ID]SummarizeFunc{agent.Claude: summarizer.summarize},
	})
	t.Cleanup(svc.Close)

	_, views := collectAndSummarize(svc)
	require.NotNil(t, views["ssh:gpu-box:claude:s10"])
	assert.Equal(t, "remote", views["ssh:gpu-box:claude:s10"].Text)
	cmds, stdins := conn.calls()
	require.Len(t, cmds, 2)
	assert.Equal(t, []string{"sh -s", "sh -s"}, cmds)
	assert.Contains(t, stdins[1], "sid='s10'")
	assert.Contains(t, summarizer.excerpts[0], "remote work")
}

// scriptedConn answers the collection script with one output and any other
// script with another.
type scriptedConn struct {
	outputs map[bool][]byte
	fakeConn
}

func (c *scriptedConn) Run(ctx context.Context, cmd string, stdin io.Reader) ([]byte, error) {
	data, _ := io.ReadAll(stdin)
	if string(data) == probeScript {
		return nil, errors.New("this host is not probed")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cmds = append(c.cmds, cmd)
	c.stdins = append(c.stdins, string(data))
	return c.outputs[string(data) == collectScript], nil
}

func (c *scriptedConn) calls() ([]string, []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.cmds...), append([]string(nil), c.stdins...)
}

// A task that leaves the list keeps its summary (issue #352), as a host that
// failed to collect does: listed again, it is not summarized again.
func TestSummaries_AreKeptWhileTheirTaskIsAway(t *testing.T) {
	host := &summaryHost{}
	host.set(hostCollection(100, "idle"), conversationLog("a"))
	summarizer := &fakeSummarizer{result: Summary{Text: "s", Remaining: []string{"x"}}}
	svc := newSummaryService(t, host, summarizer)
	collectAndSummarize(svc)

	host.set(joinLines("broken"), nil)
	svc.Collect(context.Background())
	host.set(hostCollection(100, "idle"), conversationLog("a"))
	collectAndSummarize(svc)
	assert.Equal(t, 1, summarizer.calls(), "a failed collection does not forget summaries")

	host.set(fullOutput("::panemux-tasks v2", "::now 1000", "::end"), nil)
	svc.Collect(context.Background())
	host.set(hostCollection(100, "idle"), conversationLog("a"))
	collectAndSummarize(svc)
	assert.Equal(t, 1, summarizer.calls(), "the task left the list and kept its summary")
}

// Closing the service stops the summaries in flight.
func TestSummaries_CloseStopsRunningSummaries(t *testing.T) {
	host := &summaryHost{}
	host.set(hostCollection(100, "idle"), conversationLog("a"))
	summarizer := &fakeSummarizer{gate: make(chan struct{})}
	svc := newTestService(testOptions{
		RunLocal:    host.run,
		Summarizers: map[agent.ID]SummarizeFunc{agent.Claude: summarizer.summarize},
	})
	snap := svc.Collect(context.Background())
	svc.Summaries(snap.Tasks)
	require.Eventually(t, func() bool { return summarizer.calls() == 1 }, 5*time.Second, 10*time.Millisecond)

	svc.Close()
	done := make(chan struct{})
	go func() { svc.waitSummaries(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a running summary outlived Close")
	}
	_, err := svc.RequestSummary("", "s10")
	assert.Error(t, err, "no summary starts after Close")
}

// A summary still waiting for a slot when the service closes never runs, and
// records why rather than waiting for a slot that frees only after Close.
func TestSummaries_CloseEndsASummaryWaitingForASlot(t *testing.T) {
	host := &summaryHost{}
	host.set(hostCollection(100, "idle", "idle", "idle"), conversationLog("a"))
	// The running summaries ignore the context and hold their slots until
	// released, so the waiting one can only see the service close.
	release := make(chan struct{})
	var calls atomic.Int32
	slow := func(context.Context, string) (Summary, error) {
		calls.Add(1)
		<-release
		return Summary{Text: "s", Remaining: []string{}}, nil
	}
	svc := newTestService(testOptions{RunLocal: host.run, Summarizers: map[agent.ID]SummarizeFunc{agent.Claude: slow}})
	snap := svc.Collect(context.Background())
	svc.Summaries(snap.Tasks)
	require.Eventually(t, func() bool { return calls.Load() == summaryConcurrency },
		5*time.Second, 10*time.Millisecond)

	svc.Close()
	require.Eventually(t, func() bool {
		svc.summaryMu.Lock()
		defer svc.summaryMu.Unlock()
		for _, entry := range svc.summaries {
			if entry.failure == "task summaries are closed" {
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond, "the waiting summary gave up when the service closed")
	close(release)
	svc.waitSummaries()
	assert.EqualValues(t, summaryConcurrency, calls.Load(), "the waiting summary never ran")
	svc.summaryMu.Lock()
	defer svc.summaryMu.Unlock()
	var closed int
	for _, entry := range svc.summaries {
		if entry.failure == "task summaries are closed" {
			closed++
		}
	}
	assert.Equal(t, 1, closed)
}

// A summary that runs out of time is a failure, not a hang.
func TestSummaries_TimeOut(t *testing.T) {
	host := &summaryHost{}
	host.set(hostCollection(100, "idle"), conversationLog("a"))
	summarizer := &fakeSummarizer{gate: make(chan struct{})}
	svc := newTestService(testOptions{
		RunLocal: host.run, Summarizers: map[agent.ID]SummarizeFunc{agent.Claude: summarizer.summarize},
		SummaryTimeout: 50 * time.Millisecond,
	})
	t.Cleanup(svc.Close)

	_, views := collectAndSummarize(svc)
	require.NotNil(t, views["local:claude:s10"])
	assert.Equal(t, SummaryFailed, views["local:claude:s10"].State)
}

// A log the host could not be asked for is a failure too.
func TestSummaries_ALogThatCannotBeReadIsAFailure(t *testing.T) {
	host := &summaryHost{fetchErr: errors.New("run conversation log read: exit status 1")}
	host.set(hostCollection(100, "idle"), nil)
	summarizer := &fakeSummarizer{}
	svc := newSummaryService(t, host, summarizer)

	_, views := collectAndSummarize(svc)
	assert.Zero(t, summarizer.calls())
	assert.Equal(t, &SummaryView{State: SummaryFailed, Error: "run conversation log read: exit status 1"},
		views["local:claude:s10"])
}

// An answer that arrives after its task left the list is kept for when it
// comes back.
func TestSummaries_ASummaryForATaskThatLeftIsKept(t *testing.T) {
	host := &summaryHost{}
	host.set(hostCollection(100, "idle"), conversationLog("a"))
	summarizer := &fakeSummarizer{gate: make(chan struct{}), result: Summary{Text: "late", Remaining: []string{}}}
	svc := newSummaryService(t, host, summarizer)
	snap := svc.Collect(context.Background())
	svc.Summaries(snap.Tasks)
	require.Eventually(t, func() bool { return summarizer.calls() == 1 }, 5*time.Second, 10*time.Millisecond)

	host.set(fullOutput("::panemux-tasks v2", "::now 1000", "::end"), nil)
	svc.Collect(context.Background())
	close(summarizer.gate)
	svc.waitSummaries()

	assert.Equal(t, "late", svc.Summaries(asBusy(snap.Tasks))["local:claude:s10"].Text, "the late answer was kept")
}

// Removing a host from ssh_connections drops its summaries.
func TestSummaries_AHostRemovedFromTheConfigLosesItsSummaries(t *testing.T) {
	conn := &scriptedConn{outputs: map[bool][]byte{
		true:  hostCollection(100, "idle"),
		false: conversationLog("remote work"),
	}}
	var mu sync.Mutex
	hosts := []string{"gpu-box"}
	summarizer := &fakeSummarizer{result: Summary{Text: "remote", Remaining: []string{"x"}}}
	svc := newTestService(testOptions{
		Hosts: func() []string {
			mu.Lock()
			defer mu.Unlock()
			return hosts
		},
		Dial:        func(string) (Conn, error) { return conn, nil },
		RunLocal:    localOutput(minimalOutput("local"), nil),
		Summarizers: map[agent.ID]SummarizeFunc{agent.Claude: summarizer.summarize},
	})
	t.Cleanup(svc.Close)
	snap, views := collectAndSummarize(svc)
	require.NotNil(t, views["ssh:gpu-box:claude:s10"])

	mu.Lock()
	hosts = nil
	mu.Unlock()
	svc.Collect(context.Background())
	_, err := svc.RequestSummary("gpu-box", "s10")
	assert.ErrorIs(t, err, ErrNoSummaryTask)
	mu.Lock()
	hosts = []string{"gpu-box"}
	mu.Unlock()
	assert.Nil(t, svc.Summaries(asBusy(snap.Tasks))["ssh:gpu-box:claude:s10"], "its summary was dropped")
}

// Nothing is summarized once the service is closed.
func TestSummaries_NothingStartsAfterClose(t *testing.T) {
	host := &summaryHost{}
	host.set(hostCollection(100, "idle"), conversationLog("a"))
	summarizer := &fakeSummarizer{}
	svc := newTestService(testOptions{
		RunLocal:    host.run,
		Summarizers: map[agent.ID]SummarizeFunc{agent.Claude: summarizer.summarize},
	})
	snap := svc.Collect(context.Background())
	svc.Close()

	assert.Empty(t, svc.Summaries(snap.Tasks))
	svc.waitSummaries()
	assert.Zero(t, summarizer.calls())
}

// asBusy is tasks with every state set to busy, so that asking for their
// summaries starts none.
func asBusy(tasks []Task) []Task {
	busy := append([]Task(nil), tasks...)
	for i := range busy {
		busy[i].State = domainagent.StateBusy
	}
	return busy
}

// A task in a state the dashboard cannot read may be working, its log
// growing at every poll, so like a busy one it is never summarized by the
// poll; it keeps its last summary, marked outdated, until someone asks.
func TestSummaries_AnUnknownTaskIsSummarizedOnlyWhenAsked(t *testing.T) {
	host := &summaryHost{}
	summarizer := &fakeSummarizer{result: Summary{Text: "s", Remaining: []string{"x"}}}
	svc := newSummaryService(t, host, summarizer)

	for i := 1; i <= 3; i++ {
		// "compacting" stands for a status this release does not know.
		host.set(hostCollection(100*i, "compacting"), conversationLog("a"))
		snap, views := collectAndSummarize(svc)
		require.Equal(t, domainagent.StateUnknown, snap.Tasks[0].State)
		assert.Nil(t, views["local:claude:s10"])
	}
	assert.Zero(t, summarizer.calls())

	_, err := svc.RequestSummary("", "s10")
	require.NoError(t, err)
	svc.waitSummaries()
	assert.Equal(t, 1, summarizer.calls())

	host.set(hostCollection(400, "compacting"), conversationLog("a", "b"))
	_, views := collectAndSummarize(svc)
	assert.Equal(t, 1, summarizer.calls(), "a grown log is not summarized again by the poll")
	require.NotNil(t, views["local:claude:s10"])
	assert.True(t, views["local:claude:s10"].Outdated)
}

// A log that could not be read is tried again once it changes: its view says
// the log changed since, and asking summarizes the new one.
func TestSummaries_AnUnreadableLogThatChangedCanBeSummarized(t *testing.T) {
	host := &summaryHost{}
	bad := `{"type":"x"}` + "\n"
	host.set(hostCollection(100, "compacting"), transcriptOutput(len(bad), bad))
	summarizer := &fakeSummarizer{result: Summary{Text: "Fixing the bug.", Remaining: []string{"x"}}}
	svc := newSummaryService(t, host, summarizer)
	svc.Collect(context.Background())
	_, err := svc.RequestSummary("", "s10")
	require.NoError(t, err)
	svc.waitSummaries()
	_, views := collectAndSummarize(svc)
	assert.Equal(t, &SummaryView{State: SummaryUnreadable}, views["local:claude:s10"], "the same log is not outdated")

	host.set(hostCollection(500, "compacting"), conversationLog("Fix the bug", "Working on it"))
	_, views = collectAndSummarize(svc)
	assert.Equal(t, &SummaryView{State: SummaryUnreadable, Outdated: true}, views["local:claude:s10"],
		"the log changed since it could not be read")
	assert.Zero(t, summarizer.calls())

	_, err = svc.RequestSummary("", "s10")
	require.NoError(t, err)
	svc.waitSummaries()
	_, views = collectAndSummarize(svc)
	assert.Equal(t, SummaryReady, views["local:claude:s10"].State)
	assert.False(t, views["local:claude:s10"].Outdated)
}

// A failure is outdated too once the log changes after it.
func TestSummaries_AFailureOnAnOlderLogIsOutdated(t *testing.T) {
	host := &summaryHost{}
	host.set(hostCollection(100, "idle"), conversationLog("a"))
	summarizer := &fakeSummarizer{err: errors.New("claude exited with status 1")}
	svc := newSummaryService(t, host, summarizer)
	collectAndSummarize(svc)

	host.set(hostCollection(200, "busy"), conversationLog("a", "b"))
	_, views := collectAndSummarize(svc)
	assert.Equal(t, &SummaryView{State: SummaryFailed, Error: "claude exited with status 1", Outdated: true},
		views["local:claude:s10"])
}

// A summary finishing, done or failed, changes what the task list shows, so
// it is reported once per run.
func TestSummaries_FinishedRunIsReported(t *testing.T) {
	host := &summaryHost{}
	host.set(hostCollection(100, "idle"), conversationLog("Fix the flaky test", "Found the race"))
	var finished atomic.Int32
	svc := newTestService(testOptions{
		RunLocal:    host.run,
		Summarizers: map[agent.ID]SummarizeFunc{agent.Claude: (&fakeSummarizer{result: Summary{Text: "x"}}).summarize},
		Now:         func() time.Time { return collectedAt },
		ListChanged: func() { finished.Add(1) },
	})
	t.Cleanup(svc.Close)

	collectAndSummarize(svc)
	waitProbes(svc)

	assert.Equal(t, int32(2), finished.Load(), "the summary, and the availability probe the collection started")
}
