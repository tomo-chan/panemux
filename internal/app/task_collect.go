package app

import (
	domainagent "panemux/internal/domain/agent"
	"panemux/internal/ports"
)

// rawSnapshot is one host's collection output after the observation adapter
// has read its line protocol, before the application interprets it into tasks.
// The adapter returns agent IDs as strings; the application restores the
// domain's ID type at this boundary.
type rawSnapshot struct {
	ProcessCWDs map[int]string
	// PaneIDs is the PANEMUX_PANE_ID each agent process was started with,
	// already limited to validPaneID.
	PaneIDs map[int]string
	// Agents is each collect adapter's own part of the output, by agent.
	Agents map[domainagent.ID]ports.AgentCollection
	// Answered are the waits marked answered ("Input given") when the
	// output arrived, by wait ID; not part of the host's output.
	Answered  map[string]bool
	Processes []process
	TmuxPanes []tmuxPane
	Now       int64
}

// process is the collection's own name for the ports process row.
type process = ports.Process

type tmuxPane = ports.TmuxPane

func rawSnapshotFromCollection(collection ports.HostCollection) rawSnapshot {
	agents := make(map[domainagent.ID]ports.AgentCollection, len(collection.Agents))
	for id, part := range collection.Agents {
		agents[domainagent.ID(id)] = part
	}
	return rawSnapshot{
		ProcessCWDs: collection.ProcessCWDs,
		PaneIDs:     collection.PaneIDs,
		Agents:      agents,
		Processes:   collection.Processes,
		TmuxPanes:   collection.TmuxPanes,
		Now:         collection.Now,
	}
}
