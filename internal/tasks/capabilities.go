package tasks

import (
	"panemux/internal/agent"
	"panemux/internal/ports"
)

// AgentInfo is one registered agent as the API describes it (issue #376):
// what it declares and the notes its adapters give on its own constraints.
type AgentInfo struct {
	ID           agent.ID           `json:"id"`
	DisplayName  string             `json:"display_name"`
	Notes        AgentNotes         `json:"notes"`
	Capabilities []agent.Capability `json:"capabilities"`
}

// AgentNotes are fixed texts an agent's adapters give, shown as they are.
// They name nothing about a host or a request.
type AgentNotes struct {
	// Launch is what to know before starting a new session of the agent.
	Launch string `json:"launch,omitempty"`
}

// Agents is every registered agent, in registry order.
func Agents() []AgentInfo {
	all := agent.All()
	list := make([]AgentInfo, 0, len(all))
	notes := map[agent.ID]string{}
	for _, registration := range agent.DriverRegistrations() {
		if registration.Launch != nil {
			notes[agent.ID(registration.ID)] = registration.Launch.LaunchNote()
		}
	}
	for _, d := range all {
		info := AgentInfo{ID: d.ID, DisplayName: d.DisplayName, Capabilities: d.Capabilities}
		info.Notes.Launch = notes[d.ID]
		list = append(list, info)
	}
	return list
}

// TaskAction is whether one action can be taken on a task, and why not.
type TaskAction struct {
	Status AvailabilityStatus `json:"status"`
	Reason AvailabilityReason `json:"reason,omitempty"`
	Detail string             `json:"detail,omitempty"`
}

// TaskActions are the actions a task offers. An action is absent when the
// task's agent does not declare it, or when it does not apply to the task:
// resume to a task that is not stopped.
type TaskActions struct {
	Resume  *TaskAction `json:"resume,omitempty"`
	Summary *TaskAction `json:"summary,omitempty"`
}

// TaskActions decides the actions task offers from its agent's adapters and
// what the probe of its host found. Launch and Resume refuse the same way
// whatever this says.
func (s *Service) TaskActions(task Task) TaskActions {
	var actions TaskActions
	id := agent.ID(task.Agent)
	if driver := resumeDriverFor(id); driver != nil && task.State == StateStop {
		actions.Resume = s.resumeAction(task, driver)
	}
	if adapter, ok := s.summaryPlan.lookup(task.Agent); ok {
		action := &TaskAction{Status: Available}
		switch {
		case !adapter.source.validSessionID(task.SessionID):
			action = sessionInfoMissing("the task has no session ID yet")
		case task.Log == nil:
			// RequestAgentSummary accepts only a task listed with its log.
			action = sessionInfoMissing("the conversation log has not been found")
		}
		actions.Summary = action
	}
	return actions
}

func (s *Service) resumeAction(task Task, driver ports.ResumeDriver) *TaskAction {
	id := agent.ID(task.Agent)
	switch {
	case !driver.ValidResumeSessionID(task.SessionID):
		return sessionInfoMissing("the session ID is not one " + task.Agent + " resumes")
	case task.CWD == "":
		return sessionInfoMissing("the session's working directory is not recorded")
	}
	probe := s.observer.CLIProbe(task.Host)
	a := cliAvailability(id, agent.Resume, probe)
	return &TaskAction{Status: a.Status, Reason: a.Reason, Detail: a.Detail}
}

func resumeDriverFor(id agent.ID) ports.ResumeDriver {
	for _, registration := range agent.DriverRegistrations() {
		if registration.ID == string(id) {
			return registration.Resume
		}
	}
	return nil
}

func sessionInfoMissing(detail string) *TaskAction {
	return &TaskAction{Status: Unavailable, Reason: ReasonSessionInfoMissing, Detail: detail}
}

// StateNote is what the task's agent says its state means, "" when it says
// nothing about it.
func StateNote(task Task) string {
	for _, r := range collectAdapters() {
		if string(r.id) == task.Agent {
			return r.adapter.StateNote(ports.StateNoteInput{
				State: task.State, Location: task.Location, SessionID: task.SessionID,
			})
		}
	}
	return ""
}
