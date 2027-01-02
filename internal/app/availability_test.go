package app

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/agent"
	domainagent "panemux/internal/domain/agent"
)

// probeHost answers the collection script with collection and the probe
// with probe, counting each.
type probeHost struct {
	probeErr error
	// block, when set, holds each probe until it is closed or the probe's
	// context ends, which fails the probe with probeErr.
	block      chan struct{}
	collection []byte
	probe      []byte
	mu         sync.Mutex
	probes     int
	collects   int
}

func (h *probeHost) run(ctx context.Context, script string) ([]byte, error) {
	h.mu.Lock()
	if script != probeScript {
		h.collects++
		defer h.mu.Unlock()
		return h.collection, nil
	}
	h.probes++
	block := h.block
	h.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return nil, h.probeErr
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.probe, h.probeErr
}

func (h *probeHost) probeCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.probes
}

// collectAndProbe is Collect, then waiting for the probe it started.
func collectAndProbe(svc *Service) Snapshot {
	snap := svc.Collect(context.Background())
	waitProbes(svc)
	return snap
}

func probeAnswer(lines ...string) []byte {
	answered := map[agent.ID]bool{}
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "cli" {
			answered[agent.ID(fields[1])] = true
		}
	}
	for _, id := range probeAgents {
		if !answered[id] {
			lines = append(lines, "cli "+string(id)+" "+probeFound)
		}
	}
	return []byte(probeHeader + "\n" + strings.Join(lines, "\n") + "\n::end\n")
}

func availabilityOf(list []Availability, id agent.ID, c agent.Capability) Availability {
	for _, a := range list {
		if a.Agent == id && a.Capability == c {
			return a
		}
	}
	return Availability{}
}

func TestAvailability_BeforeAnyCollectionNothingIsProbed(t *testing.T) {
	svc := newTestService(testOptions{RunLocal: (&probeHost{}).run})
	defer svc.Close()
	list := svc.Availability("")
	require.Len(t, list, 12, "collect, launch and resume of agy, claude, codex and devin")
	for _, a := range list {
		assert.Equal(t, AvailabilityUnknown, a.Status, "%+v", a)
		assert.Equal(t, ReasonNotProbed, a.Reason, "%+v", a)
	}
	assert.Equal(t, agent.ID("agy"), list[0].Agent)
	assert.Equal(t, []agent.Capability{agent.Collect, agent.Launch, agent.Resume},
		[]agent.Capability{list[0].Capability, list[1].Capability, list[2].Capability})
	assert.Equal(t, agent.Claude, list[3].Agent)
	assert.Equal(t, []agent.Capability{agent.Collect, agent.Launch, agent.Resume},
		[]agent.Capability{list[3].Capability, list[4].Capability, list[5].Capability})
}

// A missing CLI makes launch and resume unavailable and leaves collect
// alone: the logs of a CLI that was removed are still there to list.
func TestAvailability_AMissingCLIMakesLaunchAndResumeUnavailable(t *testing.T) {
	host := &probeHost{
		collection: minimalOutput("s"),
		probe:      probeAnswer("cli claude found", "cli codex missing"),
	}
	svc := newTestService(testOptions{RunLocal: host.run})
	defer svc.Close()

	snap := collectAndProbe(svc)
	require.Equal(t, HostOK, hostResult(t, snap, "").Status)
	list := svc.Availability("")

	assert.Equal(t, Availability{Agent: agent.Claude, Capability: agent.Launch, Status: Available},
		availabilityOf(list, agent.Claude, agent.Launch))
	assert.Equal(t, Available, availabilityOf(list, agent.Claude, agent.Resume).Status)
	for _, c := range []agent.Capability{agent.Launch, agent.Resume} {
		got := availabilityOf(list, agent.Codex, c)
		assert.Equal(t, Unavailable, got.Status)
		assert.Equal(t, ReasonCLIMissing, got.Reason)
		assert.Equal(t, "codex is not on PATH or in a login shell's PATH", got.Detail)
	}
	assert.Equal(t, Availability{Agent: agent.Codex, Capability: agent.Collect, Status: Available},
		availabilityOf(list, agent.Codex, agent.Collect))
}

// A probe that fails leaves the collection as it was: the host is OK and
// its tasks are listed. Launch and resume are unknown, with why.
func TestAvailability_AFailedProbeDoesNotFailTheCollection(t *testing.T) {
	exitErr := exec.Command("sh", "-c", "exit 3").Run()
	require.Error(t, exitErr)
	for name, tc := range map[string]struct {
		host   *probeHost
		detail string
	}{
		"an error":       {&probeHost{probeErr: errors.New("broken pipe")}, "agent probe failed: broken pipe"},
		"an exit status": {&probeHost{probeErr: exitErr}, "agent probe exited: exit status 3"},
		"garbled output": {&probeHost{probe: []byte("hello\n")}, "agent probe output is incomplete"},
	} {
		t.Run(name, func(t *testing.T) {
			host := tc.host
			host.collection = minimalOutput("s")
			svc := newTestService(testOptions{RunLocal: host.run})
			defer svc.Close()

			snap := collectAndProbe(svc)
			assert.Equal(t, HostOK, hostResult(t, snap, "").Status)
			assert.Empty(t, hostResult(t, snap, "").Error)
			assert.Len(t, snap.Tasks, 1)
			got := availabilityOf(svc.Availability(""), agent.Claude, agent.Launch)
			assert.Equal(t, AvailabilityUnknown, got.Status)
			assert.Equal(t, ReasonProbeFailed, got.Reason)
			assert.Equal(t, tc.detail, got.Detail)
		})
	}
}

// The probe runs with the full collection only, once per host within its
// TTL — failed or not — and again once that has passed.
func TestAvailability_TheProbeIsCachedPerHostForFiveMinutes(t *testing.T) {
	clk := &clock{now: collectedAt}
	host := &probeHost{collection: minimalOutput("s"), probeErr: errors.New("exit 1")}
	svc := newTestService(testOptions{RunLocal: host.run, Now: clk.Now})
	defer svc.Close()

	svc.CollectAttention(context.Background())
	svc.CollectHostLive(context.Background(), "")
	assert.Zero(t, host.probes, "the attention collection does not probe")
	assert.Equal(t, ReasonNotProbed, availabilityOf(svc.Availability(""), agent.Claude, agent.Launch).Reason)

	collectAndProbe(svc)
	assert.Equal(t, 1, host.probeCount())
	host.probe, host.probeErr = probeAnswer("cli claude found", "cli codex found"), nil
	clk.advance(probeTTL - time.Second)
	collectAndProbe(svc)
	assert.Equal(t, 1, host.probes, "a failure is cached too")
	assert.Equal(t, ReasonProbeFailed, availabilityOf(svc.Availability(""), agent.Claude, agent.Launch).Reason)

	clk.advance(time.Second)
	collectAndProbe(svc)
	assert.Equal(t, 2, host.probeCount())
	assert.Equal(t, Available, availabilityOf(svc.Availability(""), agent.Claude, agent.Launch).Status)
}

// A host whose collection fails is not probed.
func TestAvailability_AFailedCollectionIsNotProbed(t *testing.T) {
	host := &probeHost{collection: []byte("garbage\n")}
	svc := newTestService(testOptions{RunLocal: host.run})
	defer svc.Close()
	collectAndProbe(svc)
	assert.Zero(t, host.probeCount())
}

// A remote host is probed over its collection connection, with `sh -s` and
// the script on stdin. A probe failure belongs to that connection:
// reconnecting makes it stale, so the next full collection probes the
// replacement connection within the TTL.
func TestAvailability_ARemoteHostProbeFailureIsConnectionScoped(t *testing.T) {
	first := &fakeConn{output: minimalOutput("s")}
	second := &fakeConn{output: minimalOutput("s")}
	dialer := &fakeDialer{conns: []*fakeConn{first, second}}
	svc := newTestService(testOptions{
		Hosts:    func() []string { return []string{"build-box"} },
		Dial:     dialer.dial,
		RunLocal: (&probeHost{collection: minimalOutput("l")}).run,
	})
	defer svc.Close()

	collectAndProbe(svc)
	collectAndProbe(svc)
	assert.Equal(t, []string{"sh -s", "sh -s", "sh -s"}, first.cmds)
	assert.Equal(t, []string{collectScript, probeScript, collectScript}, first.stdins)
	got := availabilityOf(svc.Availability("build-box"), agent.Codex, agent.Resume)
	assert.Equal(t, ReasonProbeFailed, got.Reason, "the fake answers the probe with collection output")

	require.NoError(t, svc.Reconnect("build-box"))
	collectAndProbe(svc)
	assert.Equal(t, []string{collectScript, probeScript}, second.stdins,
		"the old connection's failure does not suppress probing its replacement")
	assert.Equal(t, ReasonProbeFailed, availabilityOf(svc.Availability("build-box"), agent.Codex, agent.Resume).Reason,
		"the replacement's answer is a failure too")
}

// A host removed from the configuration forgets what was found about it.
func TestAvailability_AHostRemovedFromTheConfigIsForgotten(t *testing.T) {
	conn := &fakeConn{output: minimalOutput("s")}
	hosts := []string{"build-box"}
	svc := newTestService(testOptions{
		Hosts:    func() []string { return hosts },
		Dial:     (&fakeDialer{conns: []*fakeConn{conn}}).dial,
		RunLocal: (&probeHost{collection: minimalOutput("l")}).run,
	})
	defer svc.Close()
	collectAndProbe(svc)
	assert.Equal(t, ReasonProbeFailed, availabilityOf(svc.Availability("build-box"), agent.Claude, agent.Launch).Reason)
	assert.Equal(t, Available, availabilityOf(svc.Availability("build-box"), agent.Claude, agent.Collect).Status)
	conn.output = []byte("garbage\n")
	collectAndProbe(svc)
	assert.Equal(t, ReasonProbeFailed, availabilityOf(svc.Availability("build-box"), agent.Claude, agent.Collect).Reason,
		"its failed collection is forgotten too")

	hosts = nil
	collectAndProbe(svc)
	for _, a := range svc.Availability("build-box") {
		assert.Equal(t, ReasonNotProbed, a.Reason, "%+v", a)
	}
}

// An unknown format makes the agent's collect degraded, with how many of
// each kind, a few examples and the versions seen; the change is logged
// once each way.
func TestAvailability_AnUnknownFormatDegradesCollectAndIsLoggedOnChange(t *testing.T) {
	unknown := fullOutput(
		"::panemux-tasks v2",
		"::now 1000",
		"::section claude/state",
		"::file 7.json",
		`{"pid":7,"sessionId":"s","status":"pondering","statusUpdatedAt":999000,"version":"2.3.0"}`,
		"::section ps",
		"7 1 claude",
		"::end",
	)
	host := &probeHost{collection: unknown, probe: probeAnswer("cli claude found", "cli codex found")}
	var logs []string
	svc := newTestService(testOptions{RunLocal: host.run, Logf: func(format string, args ...any) {
		logs = append(logs, strings.TrimSpace(fmt.Sprintf(format, args...)))
	}})
	defer svc.Close()

	snap := collectAndProbe(svc)
	require.Len(t, snap.Tasks, 1)
	assert.Equal(t, domainagent.StateUnknown, snap.Tasks[0].State, "listed, its state not guessed")
	got := availabilityOf(svc.Availability(""), agent.Claude, agent.Collect)
	assert.Equal(t, Availability{
		Agent: agent.Claude, Capability: agent.Collect, Status: Degraded, Reason: ReasonUnknownFormat,
		Detail:          `unknown_status 1; e.g. status "pondering"; versions 2.3.0`,
		ObservedVersion: "2.3.0",
	}, got)
	assert.Equal(t, Available, availabilityOf(svc.Availability(""), agent.Claude, agent.Launch).Status,
		"an unknown format is collect's, not launch's")
	assert.Equal(t, Available, availabilityOf(svc.Availability(""), agent.Codex, agent.Collect).Status)

	collectAndProbe(svc)
	host.collection = minimalOutput("s")
	collectAndProbe(svc)
	assert.Equal(t, Available, availabilityOf(svc.Availability(""), agent.Claude, agent.Collect).Status)
	assert.Equal(t, []string{
		`task collection on the panemux host: claude: collect degraded (unknown_format): ` +
			`unknown_status 1; e.g. status "pondering"; versions 2.3.0`,
		`task collection on the panemux host: claude: collect available again`,
	}, logs)
}

func TestFormatReport_Detail(t *testing.T) {
	var r formatReport
	assert.Empty(t, r.detail())
	for i, ex := range []string{"a", "b", "c", "d"} {
		r.add("malformed_row", ex)
		if i == 0 {
			r.add("unknown_status", "status \"x\"\x07"+strings.Repeat("y", 200))
		}
	}
	for _, v := range []struct {
		v  string
		at int64
	}{{"0.4.0", 4}, {"0.5.0", 9}, {"0.4.0", 3}, {"0.3.0", 2}, {"0.2.0", 1}, {"", 10}} {
		r.observeVersion(v.v, v.at)
	}
	detail := r.detail()
	assert.True(t, strings.HasPrefix(detail, "malformed_row 4, unknown_status 1; e.g. a | "), detail)
	assert.NotContains(t, detail, "\x07")
	assert.Contains(t, detail, "…")
	assert.NotContains(t, detail, "| c", "three examples at most")
	assert.True(t, strings.HasSuffix(detail, "; versions 0.5.0, 0.4.0, 0.3.0"), detail)
	assert.Equal(t, "0.5.0", r.newestVersion())

	var tie formatReport
	tie.observeVersion("first", 5)
	tie.observeVersion("second", 5)
	assert.Equal(t, "first", tie.newestVersion(), "of two sessions written at once, the first seen")
}

// A probe cut short because the caller gave up is not kept: the next full
// collection probes again rather than reporting a failure for five minutes.
func TestAvailability_TheProbeOutlivesTheRequestThatStartedIt(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	host := &probeHost{
		collection: minimalOutput("s"),
		probe:      probeAnswer("cli claude found", "cli codex found"),
		block:      make(chan struct{}),
	}
	svc := newTestService(testOptions{RunLocal: host.run})
	defer svc.Close()

	svc.Collect(ctx)
	cancel()
	close(host.block)
	waitProbes(svc)
	assert.Equal(t, Available, availabilityOf(svc.Availability(""), agent.Claude, agent.Launch).Status)
}

// Closing the service ends a probe in flight and waits for it; what it was
// cut short with is not kept.
func TestAvailability_ClosingTheServiceAbandonsAProbe(t *testing.T) {
	host := &probeHost{
		collection: minimalOutput("s"),
		probeErr:   errors.New("signal: killed"),
		block:      make(chan struct{}),
	}
	svc := newTestService(testOptions{RunLocal: host.run})
	svc.Collect(context.Background())
	svc.Close()
	assert.Equal(t, 1, host.probeCount())
	assert.Equal(t, ReasonNotProbed, availabilityOf(svc.Availability(""), agent.Claude, agent.Launch).Reason)
}

// The probe runs beside the collection, not inside it: the dashboard's
// list does not wait for a slow login shell, and collections that arrive
// while it runs do not start another. Until it answers nothing is probed.
func TestAvailability_TheProbeDoesNotHoldUpTheCollection(t *testing.T) {
	host := &probeHost{
		collection: minimalOutput("s"),
		probe:      probeAnswer("cli claude found", "cli codex found"),
		block:      make(chan struct{}),
	}
	svc := newTestService(testOptions{RunLocal: host.run})
	defer svc.Close()

	start := time.Now()
	for range 3 {
		snap := svc.Collect(context.Background())
		require.Equal(t, HostOK, hostResult(t, snap, "").Status)
	}
	assert.Less(t, time.Since(start), probeTimeout, "the collection returned without the probe")
	require.Eventually(t, func() bool { return host.probeCount() == 1 }, time.Second, time.Millisecond)
	svc.Collect(context.Background())
	assert.Equal(t, 1, host.probeCount(), "one probe in flight per host")
	assert.Equal(t, ReasonNotProbed, availabilityOf(svc.Availability(""), agent.Claude, agent.Launch).Reason)

	close(host.block)
	waitProbes(svc)
	assert.Equal(t, Available, availabilityOf(svc.Availability(""), agent.Claude, agent.Launch).Status)
}

// Once the TTL has passed, the previous result is reported while the next
// probe runs, and replaced when it answers.
func TestAvailability_AStaleResultIsReportedUntilTheNextProbeAnswers(t *testing.T) {
	clk := &clock{now: collectedAt}
	host := &probeHost{collection: minimalOutput("s"), probe: probeAnswer("cli claude found", "cli codex found")}
	svc := newTestService(testOptions{RunLocal: host.run, Now: clk.Now})
	defer svc.Close()
	collectAndProbe(svc)

	host.mu.Lock()
	host.probe, host.block = probeAnswer("cli claude missing", "cli codex found"), make(chan struct{})
	host.mu.Unlock()
	clk.advance(probeTTL)
	svc.Collect(context.Background())
	require.Eventually(t, func() bool { return host.probeCount() == 2 }, time.Second, time.Millisecond)
	assert.Equal(t, Available, availabilityOf(svc.Availability(""), agent.Claude, agent.Launch).Status)

	close(host.block)
	waitProbes(svc)
	assert.Equal(t, Unavailable, availabilityOf(svc.Availability(""), agent.Claude, agent.Launch).Status)
}

// A probe that runs out of its own time says so, with its own timeout, and
// a remote one leaves the connection alone: no keepalive, no redial. Its
// failure is logged once, and so is its recovery.
func TestAvailability_AProbeOutOfTimeSaysSoAndKeepsTheConnection(t *testing.T) {
	const budget = 50 * time.Millisecond
	t.Run("local", func(t *testing.T) {
		var logs []string
		host := &probeHost{
			collection: minimalOutput("s"),
			probeErr:   errors.New("run task collection: signal: killed"),
			block:      make(chan struct{}),
		}
		clk := &clock{now: collectedAt}
		logf := func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
		svc := newTestService(testOptions{RunLocal: host.run, Now: clk.Now, Logf: logf, ProbeTimeout: budget})
		defer svc.Close()

		collectAndProbe(svc)
		got := availabilityOf(svc.Availability(""), agent.Claude, agent.Launch)
		assert.Equal(t, ReasonProbeFailed, got.Reason)
		assert.Equal(t, "agent probe did not answer within 50ms", got.Detail)
		clk.advance(probeTTL)
		collectAndProbe(svc)
		assert.Equal(t, []string{"agent probe on the panemux host: failed: agent probe did not answer within 50ms"}, logs)

		host.mu.Lock()
		host.block, host.probe, host.probeErr = nil, probeAnswer("cli claude found", "cli codex found"), nil
		host.mu.Unlock()
		clk.advance(probeTTL)
		collectAndProbe(svc)
		assert.Equal(t, "agent probe on the panemux host: answered again", logs[len(logs)-1])
	})
	t.Run("remote", func(t *testing.T) {
		conn := &fakeConn{output: minimalOutput("s"), hangOn: probeScript}
		svc := newTestService(testOptions{
			Hosts:        func() []string { return []string{"build-box"} },
			Dial:         (&fakeDialer{conns: []*fakeConn{conn}}).dial,
			RunLocal:     (&probeHost{collection: minimalOutput("l")}).run,
			Logf:         func(string, ...any) {},
			ProbeTimeout: budget,
		})
		defer svc.Close()

		start := time.Now()
		collectAndProbe(svc)
		assert.Less(t, time.Since(start), pingTimeout, "nothing past the probe's budget")
		got := availabilityOf(svc.Availability("build-box"), agent.Claude, agent.Launch)
		assert.Equal(t, "agent probe on build-box did not answer within 50ms", got.Detail)
		assert.Zero(t, conn.pingCount())
		assert.Zero(t, conn.closeCount())
		assert.Same(t, Conn(conn), svc.openConn("build-box"))
	})
}

// A collection that fails leaves nothing known about collect: what the last
// good collection found is not reported as if it still held, and the next
// good one makes collect available again.
func TestAvailability_AFailedCollectionMakesCollectUnknown(t *testing.T) {
	host := &probeHost{collection: minimalOutput("s"), probe: probeAnswer("cli claude found", "cli codex found")}
	svc := newTestService(testOptions{RunLocal: host.run})
	defer svc.Close()
	collectAndProbe(svc)
	require.Equal(t, Available, availabilityOf(svc.Availability(""), agent.Claude, agent.Collect).Status)

	host.collection = []byte("garbage\n")
	snap := collectAndProbe(svc)
	require.Equal(t, HostError, snap.Hosts[0].Status)
	for _, id := range []agent.ID{agent.Claude, agent.Codex, agent.Devin} {
		got := availabilityOf(svc.Availability(""), id, agent.Collect)
		assert.Equal(t, AvailabilityUnknown, got.Status, id)
		assert.Equal(t, ReasonProbeFailed, got.Reason, id)
		assert.Equal(t, snap.Hosts[0].Error, got.Detail, id)
	}

	host.collection = minimalOutput("s")
	collectAndProbe(svc)
	assert.Equal(t, Available, availabilityOf(svc.Availability(""), agent.Claude, agent.Collect).Status)
}

// A probe finishes after the collection that started it was answered, so its
// result reaches the event stream through ProbeChanged.
func TestAvailability_AFinishedProbeIsReported(t *testing.T) {
	host := &probeHost{collection: minimalOutput("s"), probe: probeAnswer("cli claude found", "cli codex found")}
	reported := 0
	svc := newTestService(testOptions{RunLocal: host.run, ProbeChanged: func(string) { reported++ }})
	defer svc.Close()

	collectAndProbe(svc)
	assert.Equal(t, 1, reported)

	svc.reprobe("")
	waitProbes(svc)
	assert.Equal(t, 1, reported, "the same answer again changes nothing")

	host.mu.Lock()
	host.probe = probeAnswer("cli claude found", "cli codex missing")
	host.mu.Unlock()
	svc.reprobe("")
	waitProbes(svc)
	assert.Equal(t, 2, reported)
}

func TestAvailability_AFullCollectionIsReported(t *testing.T) {
	host := &probeHost{collection: minimalOutput("s"), probe: probeAnswer("cli claude found")}
	var reported []string
	svc := newTestService(testOptions{
		RunLocal:             host.run,
		AvailabilityObserved: func(host string) { reported = append(reported, host) },
	})
	defer svc.Close()

	svc.CollectHostSnapshot(context.Background(), "")
	require.Equal(t, []string{""}, reported)
}

// A collection run for a task lookup — the attach path — is a full
// collection too: what it changes about REST's availability is reported to
// the stream, the same as a dashboard collection.
func TestAvailability_ALookupCollectionIsReported(t *testing.T) {
	host := &probeHost{collection: minimalOutput("s"), probe: probeAnswer("cli claude found")}
	var mu sync.Mutex
	var reported int
	svc := newTestService(testOptions{
		RunLocal:             host.run,
		AvailabilityObserved: func(string) { mu.Lock(); reported++; mu.Unlock() },
	})
	defer svc.Close()
	collectAndProbe(svc)
	require.Equal(t, Available, availabilityOf(svc.Availability(""), agent.Claude, agent.Collect).Status)
	mu.Lock()
	before := reported
	mu.Unlock()

	host.collection = fullOutput(
		"::panemux-tasks v2",
		"::now 1000",
		"::section claude/state",
		"::file 7.json",
		`{"pid":7,"sessionId":"s","status":"pondering","statusUpdatedAt":999000,"version":"2.3.0"}`,
		"::section ps",
		"7 1 claude",
		"::end",
	)
	_, err := svc.FindTask(context.Background(), "local:claude:s")
	require.NoError(t, err)

	mu.Lock()
	after := reported
	mu.Unlock()
	assert.Greater(t, after, before, "the lookup's collection changes what REST answers, so it is reported")
	got := availabilityOf(svc.Availability(""), agent.Claude, agent.Collect)
	assert.Equal(t, Degraded, got.Status)
	assert.Equal(t, ReasonUnknownFormat, got.Reason)
}

// A cached cli_missing refusal resets the host's probe answer at once. The
// reset is an availability change, so it is published before any later
// collection: the stream must not keep the consumed cli_missing answer.
func TestAvailability_MissingCLIRefusalPublishesTheReset(t *testing.T) {
	missing := probeAnswer("cli claude missing", "cli codex found")
	first := &fakeConn{output: minimalOutput("s"), probeOutput: missing}
	dialer := &fakeDialer{conns: []*fakeConn{first}}
	var mu sync.Mutex
	reported := 0
	svc := newTestService(testOptions{
		Hosts:    func() []string { return []string{"build-box"} },
		Dial:     dialer.dial,
		RunLocal: (&probeHost{collection: minimalOutput("l")}).run,
		AvailabilityObserved: func(name string) {
			if name != "build-box" {
				return
			}
			mu.Lock()
			reported++
			mu.Unlock()
		},
	})
	defer svc.Close()

	collectAndProbe(svc)
	require.True(t, svc.cliMissing("build-box", agent.Claude))
	mu.Lock()
	reported = 0
	mu.Unlock()

	_, err := svc.Launch(context.Background(), LaunchRequest{
		Host: "build-box", Agent: AgentClaude, CWD: "/w", Prompt: "go",
	})
	require.Error(t, err)
	require.False(t, svc.cliMissing("build-box", agent.Claude),
		"the refusal must consume the cached missing answer")
	cleared := availabilityOf(svc.Availability("build-box"), agent.Claude, agent.Launch)
	require.Equal(t, AvailabilityUnknown, cleared.Status)
	require.Equal(t, ReasonNotProbed, cleared.Reason)

	mu.Lock()
	got := reported
	mu.Unlock()
	assert.Equal(t, 1, got,
		"clearing the answer changes availability, so the refusal must report it before another collection")
}

// A host falling out of observation is the same probe reset: its consumed
// answer is published once as not_probed, not on every later membership sync.
func TestAvailability_RemovingAHostPublishesTheProbeReset(t *testing.T) {
	hosts := []string{"build-box"}
	missing := probeAnswer("cli claude missing", "cli codex found")
	first := &fakeConn{output: minimalOutput("s"), probeOutput: missing}
	dialer := &fakeDialer{conns: []*fakeConn{first}}
	var mu sync.Mutex
	reported := 0
	svc := newTestService(testOptions{
		Hosts:    func() []string { return append([]string(nil), hosts...) },
		Dial:     dialer.dial,
		RunLocal: (&probeHost{collection: minimalOutput("l")}).run,
		AvailabilityObserved: func(name string) {
			if name != "build-box" {
				return
			}
			mu.Lock()
			reported++
			mu.Unlock()
		},
	})
	defer svc.Close()

	collectAndProbe(svc)
	require.True(t, svc.cliMissing("build-box", agent.Claude))
	mu.Lock()
	reported = 0
	mu.Unlock()

	hosts = nil
	svc.Hosts()

	assert.False(t, svc.cliMissing("build-box", agent.Claude))
	cleared := availabilityOf(svc.Availability("build-box"), agent.Claude, agent.Launch)
	assert.Equal(t, ReasonNotProbed, cleared.Reason)
	mu.Lock()
	got := reported
	mu.Unlock()
	assert.Equal(t, 1, got, "dropping the probe answer is an availability change")

	svc.Hosts()
	mu.Lock()
	got = reported
	mu.Unlock()
	assert.Equal(t, 1, got, "an already-removed host is not published again")
}

// Reconnecting a host is the explicit reset of its probe answer: REST
// reports the host as unprobed, and the next full collection probes the
// replacement connection even within the old answer's TTL.
func TestAvailability_ReconnectClearsTheProbeAnswer(t *testing.T) {
	for name, tc := range map[string]struct {
		wantReason AvailabilityReason
		firstProbe []byte
	}{
		"success": {firstProbe: probeAnswer("cli claude found", "cli codex found"), wantReason: ""},
		"failure": {firstProbe: []byte("garbage\n"), wantReason: ReasonProbeFailed},
	} {
		t.Run(name, func(t *testing.T) {
			probe := probeAnswer("cli claude found", "cli codex found")
			first := &fakeConn{output: minimalOutput("s"), probeOutput: tc.firstProbe}
			second := &fakeConn{output: minimalOutput("s"), probeOutput: probe}
			dialer := &fakeDialer{conns: []*fakeConn{first, second}}
			var mu sync.Mutex
			probeReports := 0
			svc := newTestService(testOptions{
				Hosts:    func() []string { return []string{"build-box"} },
				Dial:     dialer.dial,
				RunLocal: (&probeHost{collection: minimalOutput("l")}).run,
				ProbeChanged: func(name string) {
					if name != "build-box" {
						return
					}
					mu.Lock()
					probeReports++
					mu.Unlock()
				},
			})
			defer svc.Close()
			reports := func() int {
				mu.Lock()
				defer mu.Unlock()
				return probeReports
			}

			collectAndProbe(svc)
			initial := availabilityOf(svc.Availability("build-box"), agent.Claude, agent.Resume)
			if tc.wantReason == "" {
				require.Equal(t, Available, initial.Status)
			} else {
				require.Equal(t, tc.wantReason, initial.Reason)
			}
			require.Equal(t, 1, reports())

			require.NoError(t, svc.Reconnect("build-box"))
			cleared := availabilityOf(svc.Availability("build-box"), agent.Claude, agent.Resume)
			assert.Equal(t, AvailabilityUnknown, cleared.Status)
			assert.Equal(t, ReasonNotProbed, cleared.Reason)

			collectAndProbe(svc)
			assert.Equal(t, []string{collectScript, probeScript}, second.stdinScripts(),
				"the next full collection probes the replacement connection")
			assert.Equal(t, Available,
				availabilityOf(svc.Availability("build-box"), agent.Claude, agent.Resume).Status)
			assert.Equal(t, 2, reports(), "the answer changes from not_probed back to the probe result")
		})
	}
}

// A probe that started before a manual reconnect belongs to the host's old
// probe generation. It is not written when it finishes afterwards, and the
// collection after reconnect starts a new probe without waiting for the old
// one to finish first.
func TestAvailability_AProbeStartedBeforeReconnectDoesNotWriteAfterIt(t *testing.T) {
	firstAnswer := probeAnswer("cli claude found", "cli codex found")
	secondAnswer := probeAnswer("cli claude missing", "cli codex found")
	first := &controlledProbeConn{
		fakeConn: &fakeConn{output: minimalOutput("s"), probeOutput: firstAnswer},
		block:    make(chan struct{}),
		started:  make(chan struct{}),
	}
	second := &fakeConn{output: minimalOutput("s"), probeOutput: secondAnswer}
	var dialMu sync.Mutex
	dials := 0
	svc := newTestService(testOptions{
		Hosts: func() []string { return []string{"build-box"} },
		Dial: func(string) (Conn, error) {
			dialMu.Lock()
			defer dialMu.Unlock()
			dials++
			if dials == 1 {
				return first, nil
			}
			return second, nil
		},
		RunLocal: (&probeHost{collection: minimalOutput("l")}).run,
	})
	defer svc.Close()

	snap := svc.Collect(context.Background())
	require.Equal(t, HostOK, hostResult(t, snap, "build-box").Status)
	select {
	case <-first.started:
	case <-time.After(time.Second):
		require.Fail(t, "the first probe did not start")
	}

	require.NoError(t, svc.Reconnect("build-box"))
	snap = svc.Collect(context.Background())
	require.Equal(t, HostOK, hostResult(t, snap, "build-box").Status)
	require.Eventually(t, func() bool {
		scripts := second.stdinScripts()
		return len(scripts) == 2 && scripts[1] == probeScript
	}, time.Second, time.Millisecond, "the next collection starts a probe in the new generation")

	close(first.block)
	waitProbes(svc)
	got := availabilityOf(svc.Availability("build-box"), agent.Claude, agent.Resume)
	assert.Equal(t, Unavailable, got.Status)
	assert.Equal(t, ReasonCLIMissing, got.Reason, "the replacement probe's answer, not the pre-reconnect one")
}

// A lightweight live observation recomputes availability too: a connection
// dropped outside any collection — a terminal or board run that broke it —
// leaves the probe non-current, and the next observation reconciles the
// stream rather than waiting for a full collection.
func TestAvailability_ALiveCollectionIsReported(t *testing.T) {
	host := &probeHost{collection: minimalOutput("s"), probe: probeAnswer("cli claude found")}
	var mu sync.Mutex
	var reported int
	svc := newTestService(testOptions{
		RunLocal:             host.run,
		AvailabilityObserved: func(string) { mu.Lock(); reported++; mu.Unlock() },
	})
	defer svc.Close()
	collectAndProbe(svc)
	mu.Lock()
	before := reported
	mu.Unlock()

	svc.CollectHostLive(context.Background(), "")
	mu.Lock()
	after := reported
	mu.Unlock()
	assert.Greater(t, after, before)
}
