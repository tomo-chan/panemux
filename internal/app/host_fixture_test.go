package tasks

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"panemux/internal/adapters/hostlink"
	"panemux/internal/agent"
	"panemux/internal/hostexec"
	"panemux/internal/ports"
)

// The task-core service tests need host fixtures in the exact protocol the
// observation adapter sends and reads. They are captured through hostlink's
// public observer behavior with a recording host, not through its composition
// internals; production code consumes only ports.HostObserver.

const (
	collectHeader = "::panemux-tasks v2"
	sectionCWD    = "cwd"

	probeHeader  = "::panemux-probe v1"
	probeFound   = "found"
	probeMissing = "missing"
	probeTimeout = 5 * time.Second
	probeTTL     = 5 * time.Minute
)

var (
	scriptedSection = regexp.MustCompile(`echo '::section ([A-Za-z0-9_/-]+)'`)
	probeCommand    = regexp.MustCompile(`(?m)^probe_cli ([A-Za-z0-9_-]+)$`)
)

type hostObservationScripts struct {
	full      string
	live      string
	probe     string
	fullParts []string
	liveParts []string
}

// hostScriptCapture answers the scripts an observer sends. It derives the
// sections and probe IDs from those scripts, so the answer is complete even
// when the fixture agent is compiled in.
type hostScriptCapture struct {
	scripts []string
	mu      sync.Mutex
}

func (c *hostScriptCapture) run(_ context.Context, script string) ([]byte, error) {
	c.mu.Lock()
	c.scripts = append(c.scripts, script)
	c.mu.Unlock()
	if strings.Contains(script, "probe_cli ") {
		lines := []string{probeHeader}
		for _, match := range probeCommand.FindAllStringSubmatch(script, -1) {
			lines = append(lines, "cli "+match[1]+" "+probeFound)
		}
		lines = append(lines, "::end")
		return []byte(strings.Join(lines, "\n") + "\n"), nil
	}
	lines := []string{collectHeader, "::now 1000"}
	for _, match := range scriptedSection.FindAllStringSubmatch(script, -1) {
		lines = append(lines, "::section "+match[1])
	}
	lines = append(lines, "::end")
	return []byte(strings.Join(lines, "\n") + "\n"), nil
}

func (c *hostScriptCapture) take() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.scripts) != 1 {
		panic(fmt.Sprintf("host fixture captured %d scripts, want 1", len(c.scripts)))
	}
	script := c.scripts[0]
	c.scripts = nil
	return script
}

func (c *hostScriptCapture) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.scripts)
}

func scriptSections(script string) []string {
	var names []string
	for _, match := range scriptedSection.FindAllStringSubmatch(script, -1) {
		names = append(names, match[1])
	}
	return names
}

func captureHostObservationScripts() hostObservationScripts {
	capture := &hostScriptCapture{}
	pool := hostexec.New(hostexec.Options{RunLocal: capture.run})
	observer := hostlink.New(hostlink.Options{Execution: pool, Registrations: agent.Registrations()})
	captureOne := func(mode ports.HostCollectionMode) string {
		if _, err := observer.Collect(context.Background(), "", mode); err != nil {
			panic(fmt.Sprintf("capture collection fixture: %v", err))
		}
		return capture.take()
	}
	full := captureOne(ports.HostCollectionFull)
	live := captureOne(ports.HostCollectionLive)

	observer.StartProbe("")
	for deadline := time.Now().Add(time.Second); capture.count() == 0; {
		if time.Now().After(deadline) {
			panic("capture probe fixture: probe did not start")
		}
		time.Sleep(time.Millisecond)
	}
	probe := capture.take()
	observer.Close()
	pool.Close()
	return hostObservationScripts{
		full: full, live: live, probe: probe,
		fullParts: scriptSections(full), liveParts: scriptSections(live),
	}
}

var hostScripts = captureHostObservationScripts()

var (
	collectScript   = hostScripts.full
	attentionScript = hostScripts.live
	probeScript     = hostScripts.probe
)

var probeAgents = func() []agent.ID {
	var ids []agent.ID
	for _, match := range probeCommand.FindAllStringSubmatch(probeScript, -1) {
		ids = append(ids, agent.ID(match[1]))
	}
	return ids
}()

type collectRun struct {
	script   string
	sections []string
	mode     ports.HostCollectionMode
}

var collectPlan = struct {
	full collectRun
	live collectRun
}{
	full: collectRun{mode: ports.HostCollectionFull, script: hostScripts.full, sections: hostScripts.fullParts},
	live: collectRun{mode: ports.HostCollectionLive, script: hostScripts.live, sections: hostScripts.liveParts},
}

// parseCollectOutput reads out through the observer's public Collect method;
// its recording host returns out for whichever fixed script it is sent.
func parseCollectOutput(out []byte, run collectRun) (rawSnapshot, error) {
	pool := hostexec.New(hostexec.Options{
		RunLocal: func(context.Context, string) ([]byte, error) { return out, nil },
	})
	observer := hostlink.New(hostlink.Options{Execution: pool, Registrations: agent.Registrations()})
	collection, err := observer.Collect(context.Background(), "", run.mode)
	observer.Close()
	pool.Close()
	if err != nil {
		return rawSnapshot{}, err
	}
	return rawSnapshotFromCollection(collection), nil
}

func waitProbes(svc *Service) {
	if waiter, ok := svc.observer.(interface{ WaitForProbes() }); ok {
		waiter.WaitForProbes()
	}
}
