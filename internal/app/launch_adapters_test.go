package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/agent"
	"panemux/internal/session"
)

// Every agent the registry says launches has a launch port registered under
// its ID, every agent that resumes has a resume port, and the application
// accepts the real composition.
func TestLaunchAdapters_MatchTheRegistry(t *testing.T) {
	_, err := ComposeLaunch(agent.DriverRegistrations(), session.ValidateRemotePath)
	require.NoError(t, err)

	launches, resumes := map[agent.ID]bool{}, map[agent.ID]bool{}
	for _, registration := range agent.DriverRegistrations() {
		launches[agent.ID(registration.ID)] = registration.Launch != nil
		resumes[agent.ID(registration.ID)] = registration.Resume != nil
	}
	for _, d := range agent.All() {
		assert.Equal(t, d.Has(agent.Launch), launches[d.ID], "launch: %s", d.ID)
		assert.Equal(t, d.Has(agent.Resume), resumes[d.ID], "resume: %s", d.ID)
	}
}

// An agent the registry knows but that declares neither launch nor resume
// is refused before anything runs.
func TestLaunchAndResume_AnAgentWithoutTheCapabilityRunsNothing(t *testing.T) {
	svc := newTestService(testOptions{Rand: launchRand(), RunLocal: func(context.Context, string) ([]byte, error) {
		t.Fatal("ran a script for an agent that cannot be launched")
		return nil, nil
	}})
	defer svc.Close()
	require.True(t, agent.Cursor.Valid())
	_, err := svc.Launch(context.Background(), LaunchRequest{Agent: string(agent.Cursor), CWD: "/w", Prompt: "go"})
	assert.ErrorIs(t, err, ErrInvalidLaunch)
	assert.ErrorContains(t, err, `agent "cursor" cannot be launched`)
	_, err = svc.Resume(context.Background(), "", string(agent.Cursor), testSessionID)
	assert.ErrorIs(t, err, ErrInvalidLaunch)
	assert.ErrorContains(t, err, `agent "cursor" cannot be resumed`)
}

func TestCanLaunch(t *testing.T) {
	svc := newTestService(testOptions{})
	defer svc.Close()
	assert.True(t, svc.CanLaunch("agy"))
	assert.True(t, svc.CanLaunch(AgentClaude))
	assert.True(t, svc.CanLaunch(AgentCodex))
	assert.True(t, svc.CanLaunch(AgentDevin))
	assert.False(t, svc.CanLaunch(string(agent.Cursor)))
	assert.False(t, svc.CanLaunch(""))
	want := []string{"agy", AgentClaude, AgentCodex, AgentDevin}
	if _, ok := agent.Lookup(agent.ID("panemux-fixture-agent")); ok {
		want = append(want, "panemux-fixture-agent")
	}
	assert.Equal(t, want, svc.LaunchAgents())
}

// probedLaunchHost is a panemux host whose collection, probe and launch
// script answer as set, counting the launches.
type probedLaunchHost struct {
	probeHost
	launches int
}

func (h *probedLaunchHost) run(ctx context.Context, script string) ([]byte, error) {
	if strings.Contains(script, "say() { printf '::panemux-launch") {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.launches++
		return []byte("::panemux-launch ok\n"), nil
	}
	return h.probeHost.run(ctx, script)
}

func (h *probedLaunchHost) counts() (launches, collects, probes int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.launches, h.collects, h.probes
}

// An agent whose CLI the host's probe did not find is refused before
// anything runs, as the launch script would refuse it. That refusal drops
// the cached answer without probing by itself; the next full collection
// probes again, so a CLI installed since is found for a later try.
func TestLaunchAndResume_ACLIMissingOnTheHostIsRefusedBeforeAnythingRuns(t *testing.T) {
	host := &probedLaunchHost{probeHost: probeHost{
		collection: minimalOutput("s"),
		probe:      probeAnswer("cli claude missing", "cli codex found"),
	}}
	svc := newTestService(testOptions{RunLocal: host.run})
	defer svc.Close()
	collectAndProbe(svc)

	_, err := svc.Launch(context.Background(), LaunchRequest{Agent: AgentClaude, CWD: "/w", Prompt: "go"})
	var refused *LaunchError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, RefusedNoClaude, refused.Code)
	assert.EqualError(t, err, "claude was not found on the host")
	waitProbes(svc)
	launches, _, probes := host.counts()
	assert.Equal(t, 0, launches)
	assert.Equal(t, 1, probes, "the refusal only drops the answer; it does not probe by itself")

	collectAndProbe(svc)
	_, collects, probes := host.counts()
	assert.Equal(t, 2, probes, "the next full collection probes again")

	_, err = svc.Resume(context.Background(), "", AgentClaude, testSessionID)
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, RefusedNoClaude, refused.Code)
	waitProbes(svc)
	launches, collectsAfter, probes := host.counts()
	assert.Equal(t, 0, launches)
	assert.Equal(t, collects, collectsAfter, "refused before the host is collected for the resume")
	assert.Equal(t, 2, probes, "the resume refusal only drops the answer too")

	_, err = svc.Launch(context.Background(), LaunchRequest{Agent: AgentCodex, CWD: "/w", Prompt: "go"})
	require.NoError(t, err, "another agent's CLI is there")

	host.mu.Lock()
	host.probe = probeAnswer("cli claude found", "cli codex found")
	host.mu.Unlock()
	collectAndProbe(svc)
	_, err = svc.Launch(context.Background(), LaunchRequest{Agent: AgentClaude, CWD: "/w", Prompt: "go"})
	require.NoError(t, err, "found once the next full collection probes again")
}

// What is not known to be missing is not a reason to refuse: before any
// probe, when the probe failed, and when the collection of the agent is
// degraded by an unknown format, a launch and a resume both run, and the
// launch script finds out for itself.
func TestLaunchAndResume_WhatIsNotKnownToBeMissingIsLeftToTheLaunchScript(t *testing.T) {
	runningID := "11111111-2222-4333-8444-555555555555"
	available := stoppedOutput(testSessionID, "/w", runningID)
	degraded := []byte(strings.Replace(string(available), `"status":"busy"`, `"status":"paused"`, 1))
	for _, tt := range []struct {
		probeErr      error
		name          string
		wantLaunch    AvailabilityReason
		wantCollect   AvailabilityStatus
		probe         []byte
		collection    []byte
		collectsFirst bool
	}{
		{name: "not probed", collection: available, wantLaunch: ReasonNotProbed},
		{name: "probe failed", collection: available, probeErr: errors.New("exit 1"), collectsFirst: true,
			wantLaunch: ReasonProbeFailed, wantCollect: Available},
		{name: "probe failed, collect degraded", collection: degraded, probeErr: errors.New("exit 1"),
			collectsFirst: true, wantLaunch: ReasonProbeFailed, wantCollect: Degraded},
		{name: "CLI found, collect degraded", collection: degraded,
			probe: probeAnswer("cli claude found", "cli codex found"), collectsFirst: true, wantCollect: Degraded},
	} {
		t.Run(tt.name, func(t *testing.T) {
			host := &probedLaunchHost{probeHost: probeHost{
				collection: tt.collection, probe: tt.probe, probeErr: tt.probeErr,
			}}
			svc := newTestService(testOptions{Now: func() time.Time { return time.Unix(1000, 0) }, RunLocal: host.run})
			defer svc.Close()
			if tt.collectsFirst {
				collectAndProbe(svc)
			}
			list := svc.Availability("")
			assert.Equal(t, tt.wantLaunch, availabilityOf(list, agent.Claude, agent.Launch).Reason)
			if tt.collectsFirst {
				assert.Equal(t, tt.wantCollect, availabilityOf(list, agent.Claude, agent.Collect).Status)
			}

			_, err := svc.Launch(context.Background(), LaunchRequest{Agent: AgentClaude, CWD: "/w", Prompt: "go"})
			require.NoError(t, err)
			_, err = svc.Resume(context.Background(), "", AgentClaude, testSessionID)
			require.NoError(t, err)
			launches, _, _ := host.counts()
			assert.Equal(t, 2, launches, "the launch and the resume both ran")
		})
	}
}

// A remote host's probe answer belongs to the configured host, so an
// automatic connection replacement keeps it. The explicit reconnect is the
// reset: it clears a cached cli_missing, and the next full collection probes
// the replacement connection.
func TestCLIMissing_ReconnectClearsTheAnswerAndProbesAgain(t *testing.T) {
	missing := probeAnswer("cli claude missing", "cli codex found")
	first := &fakeConn{output: minimalOutput("s"), probeOutput: missing}
	second := &fakeConn{output: minimalOutput("s"), probeOutput: missing}
	dialer := &fakeDialer{conns: []*fakeConn{first, second}}
	svc := newTestService(testOptions{Hosts: func() []string { return []string{"build-box"} },
		Dial: dialer.dial, RunLocal: (&probeHost{collection: minimalOutput("l")}).run})
	defer svc.Close()

	collectAndProbe(svc)
	assert.True(t, svc.cliMissing("build-box", agent.Claude))
	assert.False(t, svc.cliMissing("build-box", agent.Codex), "the probe answered that codex is present")

	require.NoError(t, svc.Reconnect("build-box"))
	assert.False(t, svc.cliMissing("build-box", agent.Claude), "the explicit reconnect clears the host's answer")
	collectAndProbe(svc)
	assert.True(t, svc.cliMissing("build-box", agent.Claude))
	assert.Equal(t, []string{collectScript, probeScript}, second.stdinScripts(),
		"the next full collection probes again")
}

// Forgetting a host while its configuration is removed drops the host's
// probe answer even when the host is added back before a membership sync.
func TestCLIMissing_ForgetHostAcrossRemovalAndReaddDropsProbe(t *testing.T) {
	hosts := []string{"build-box"}
	missing := probeAnswer("cli claude missing", "cli codex found")
	first := &fakeConn{output: minimalOutput("s"), probeOutput: missing}
	second := &fakeConn{output: minimalOutput("s"), probeOutput: missing}
	dialer := &fakeDialer{conns: []*fakeConn{first, second}}
	svc := newTestService(testOptions{
		Hosts:    func() []string { return append([]string(nil), hosts...) },
		Dial:     dialer.dial,
		RunLocal: (&probeHost{collection: minimalOutput("l")}).run,
	})
	defer svc.Close()

	collectAndProbe(svc)
	require.True(t, svc.cliMissing("build-box", agent.Claude))

	hosts = nil
	svc.ForgetHost("build-box")
	hosts = []string{"build-box"}
	svc.ForgetHost("build-box")

	assert.False(t, svc.cliMissing("build-box", agent.Claude),
		"removing the host from observation must drop its cached probe answer")
	collectAndProbe(svc)
	assert.Equal(t, []string{collectScript, probeScript}, second.stdinScripts(),
		"the first collection after re-adding the host probes it again")
}

// A cached cli_missing still refuses the launch that saw it, but the refusal
// only drops that answer. It does not dial or probe by itself; without an
// answer the next action is not_probed, and the next full collection probes.
func TestCLIMissing_RefusalClearsTheAnswerWithoutDialing(t *testing.T) {
	missing := probeAnswer("cli claude missing", "cli codex found")
	first := &fakeConn{output: minimalOutput("s"), probeOutput: missing}
	second := &fakeConn{output: minimalOutput("s"), probeOutput: missing}
	dialer := &fakeDialer{conns: []*fakeConn{first, second}}
	svc := newTestService(testOptions{
		Hosts:    func() []string { return []string{"build-box"} },
		Dial:     dialer.dial,
		RunLocal: (&probeHost{collection: minimalOutput("l")}).run,
	})
	defer svc.Close()

	collectAndProbe(svc)
	require.True(t, svc.cliMissing("build-box", agent.Claude))
	svc.execution.Forget("build-box")

	_, err := svc.Launch(context.Background(), LaunchRequest{
		Host: "build-box", Agent: AgentClaude, CWD: "/w", Prompt: "go",
	})
	var refused *LaunchError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, RefusedNoClaude, refused.Code)
	waitProbes(svc)
	assert.False(t, svc.cliMissing("build-box", agent.Claude),
		"the refusal drops the cached answer instead of keeping it until the TTL")
	assert.Equal(t, 1, dialer.callCount(), "the refusal does not create a connection")

	collectAndProbe(svc)
	assert.Equal(t, 2, dialer.callCount())
	assert.Equal(t, []string{collectScript, probeScript}, second.stdinScripts(),
		"the next full collection probes the host again")
}
