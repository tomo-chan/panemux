package board

import "time"

// PaneParticipation records detection and self-reports.
// Instructed remains false for API compatibility; Board never writes instructions.
type PaneParticipation struct {
	LastReport *time.Time `json:"last_report,omitempty"`
	PaneID     string     `json:"pane_id"`
	Host       string     `json:"host"`
	AgentType  string     `json:"agent_type"`
	Instructed bool       `json:"instructed"`
}

// RecordParticipation publishes a bootstrap snapshot for concurrent API readers.
func (c *BoardCache) RecordParticipation(paneID, host, agentType string, _ bool) {
	next := PaneParticipation{PaneID: paneID, Host: host, AgentType: agentType, Instructed: false}
	c.mu.Lock()
	old, had := c.participation[paneID]
	c.participation[paneID] = next
	c.mu.Unlock()
	if !had || old != next {
		c.notify()
	}
}

func (c *BoardCache) ParticipationSnapshot() map[string]PaneParticipation {
	c.mu.RLock()
	defer c.mu.RUnlock()
	result := make(map[string]PaneParticipation, len(c.participation))
	for id, state := range c.participation {
		result[id] = state
	}
	for id, status := range c.paneStatusesLocked() {
		state := result[id]
		state.PaneID = id
		at := status.UpdatedAt
		state.LastReport = &at
		result[id] = state
	}
	return result
}

// SyncParticipation follows eligible panes while preserving historical reports.
func (c *BoardCache) SyncParticipation(panes map[string]string) {
	changed := false
	c.mu.Lock()
	for id := range c.participation {
		if _, ok := panes[id]; !ok {
			delete(c.participation, id)
			changed = true
		}
	}
	for id, host := range panes {
		if old, ok := c.participation[id]; !ok || old.Host != host {
			c.participation[id] = PaneParticipation{PaneID: id, Host: host}
			changed = true
		}
	}
	c.mu.Unlock()
	if changed {
		c.notify()
	}
}
