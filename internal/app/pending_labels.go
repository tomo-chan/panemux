package app

import (
	"sync"
	"time"

	domainagent "panemux/internal/domain/agent"
	"panemux/internal/ports"
)

// PendingLabels holds the labels a new task was started with until its
// session ID is known (issue #264). This is the lifecycle of every agent
// whose launch driver leaves the ID to the agent: the session ID appears only
// once the agent has been given its first instruction, after
// any start-up screen it stops at. The labels are kept by (host, agent, tmux
// session); internal/domain/agent's ClaimLabels decides, at each collection,
// whether a session there gets them, they keep waiting or they are dropped.
// Their host gone from the snapshot drops them too, and a host that was not
// collected keeps them as they are.
//
// A session ID is matched within its host only, as a record's key is. They
// are kept in memory only: a panemux restart drops them.
type PendingLabels struct {
	now     func() time.Time
	logf    func(format string, args ...any)
	entries map[pendingLabelsKey]pendingLabelsEntry
	mu      sync.Mutex
}

type pendingLabelsKey struct {
	host, agent, tmuxSession string
}

type pendingLabelsEntry struct {
	since  time.Time
	labels []string
}

// NewPendingLabels returns an empty set. now defaults to time.Now, and logf,
// where ambiguous sessions are reported, to logging nothing.
func NewPendingLabels(now func() time.Time, logf func(format string, args ...any)) *PendingLabels {
	if now == nil {
		now = time.Now
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &PendingLabels{now: now, logf: logf, entries: map[pendingLabelsKey]pendingLabelsEntry{}}
}

// Add keeps labels for the task of agent started in tmuxSession on host.
func (p *PendingLabels) Add(host, agent, tmuxSession string, labels []string) {
	if len(labels) == 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.entries[pendingLabelsKey{host, agent, tmuxSession}] = pendingLabelsEntry{
		since: p.now(), labels: append([]string(nil), labels...),
	}
}

// Len is how many tasks still wait for their labels.
func (p *PendingLabels) Len() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.entries)
}

// PendingLabelsHost is one host in a collection snapshot. Collected means
// the host's task list can be trusted for label claiming; a host present
// without Collected keeps its pending labels unchanged.
type PendingLabelsHost struct {
	Name      string
	Collected bool
}

// PendingLabelsSnapshot is the launch use case's narrow read of a task
// collection: which hosts were collected, and where each collected agent
// session runs. The task core owns how those placements are derived.
type PendingLabelsSnapshot struct {
	Hosts []PendingLabelsHost
	Tasks []domainagent.Placement
}

// Apply records, through put, the labels of every task snap shows the
// session of in its tmux session, and drops the labels that can no longer be
// recorded (see PendingLabels). A host that was not collected keeps its
// labels as they are. A failed put keeps the labels for the next collection.
func (p *PendingLabels) Apply(snap PendingLabelsSnapshot, put func(ports.TaskRecord) error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.entries) == 0 {
		return
	}
	hosts := make(map[string]bool, len(snap.Hosts))
	for _, h := range snap.Hosts {
		hosts[h.Name] = h.Collected
	}
	now := p.now()
	sessions := append([]domainagent.Placement(nil), snap.Tasks...)
	for key, entry := range p.entries {
		collected, known := hosts[key.host]
		if !known {
			delete(p.entries, key)
			continue
		}
		if !collected {
			continue
		}
		target := domainagent.Placement{
			Key: domainagent.Key{Host: key.host, Vendor: key.agent}, TmuxSession: key.tmuxSession,
		}
		switch claim, ids := domainagent.ClaimLabels(target, now.Sub(entry.since), sessions); claim {
		case domainagent.ClaimAmbiguous:
			p.logf("task labels for tmux session %s on %s dropped: %d %s sessions run there",
				key.tmuxSession, pendingHostName(key.host), len(ids), key.agent)
			delete(p.entries, key)
		case domainagent.ClaimRecord:
			if put(ports.TaskRecord{Host: key.host, Agent: key.agent, SessionID: ids[0], Labels: entry.labels}) == nil {
				delete(p.entries, key)
			}
		case domainagent.ClaimExpired:
			delete(p.entries, key)
		case domainagent.ClaimWait:
		}
	}
}

func pendingHostName(host string) string {
	if host == "" {
		return "the panemux host"
	}
	return host
}
