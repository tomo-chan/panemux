package app

import (
	domainagent "panemux/internal/domain/agent"
	"panemux/internal/ports"
)

// AgentInfo is one registered agent as the API describes it (issue #376):
// what it declares and the notes its adapters give on its own constraints.
type AgentInfo struct {
	ID           domainagent.ID           `json:"id"`
	DisplayName  string                   `json:"display_name"`
	Notes        AgentNotes               `json:"notes"`
	Capabilities []domainagent.Capability `json:"capabilities"`
}

// AgentNotes are fixed texts an agent's adapters give, shown as they are.
// They name nothing about a host or a request.
type AgentNotes struct {
	// Launch is what to know before starting a new session of the agent.
	Launch string `json:"launch,omitempty"`
}

// Agents is every registered agent, in registration order.
func Agents(registrations []ports.AgentRegistration) []AgentInfo {
	list := make([]AgentInfo, 0, len(registrations))
	notes := map[domainagent.ID]string{}
	for _, registration := range registrations {
		if registration.Launch != nil {
			notes[domainagent.ID(registration.ID)] = registration.Launch.LaunchNote()
		}
	}
	for _, registration := range registrations {
		id := domainagent.ID(registration.ID)
		info := AgentInfo{
			ID: id, DisplayName: registration.DisplayName, Capabilities: registrationCapabilities(registration),
		}
		info.Notes.Launch = notes[id]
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
	id := domainagent.ID(task.Agent)
	if driver := s.resumeDriverFor(id); driver != nil && task.State == domainagent.StateStop {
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
	id := domainagent.ID(task.Agent)
	switch {
	case !driver.ValidResumeSessionID(task.SessionID):
		return sessionInfoMissing("the session ID is not one " + task.Agent + " resumes")
	case task.CWD == "":
		return sessionInfoMissing("the session's working directory is not recorded")
	}
	probe := s.observer.CLIProbe(task.Host)
	a := cliAvailability(id, domainagent.Resume, probe)
	return &TaskAction{Status: a.Status, Reason: a.Reason, Detail: a.Detail}
}

func (s *Service) resumeDriverFor(id domainagent.ID) ports.ResumeDriver {
	for _, registration := range s.registrations {
		if registration.ID == string(id) {
			return registration.Resume
		}
	}
	return nil
}

func sessionInfoMissing(detail string) *TaskAction {
	return &TaskAction{Status: Unavailable, Reason: ReasonSessionInfoMissing, Detail: detail}
}

// Agents is every registered agent this service interprets, in registration
// order.
func (s *Service) Agents() []AgentInfo { return Agents(s.registrations) }

// StateNote is what the task's agent says its state means according to this
// service's registrations, "" when it says nothing about it.
func (s *Service) StateNote(task Task) string { return StateNote(s.registrations, task) }

// StateNote is what the task's agent says its state means, "" when it says
// nothing about it.
func StateNote(registrations []ports.AgentRegistration, task Task) string {
	for _, r := range collectAdapters(registrations) {
		if string(r.id) == task.Agent {
			return r.adapter.StateNote(ports.StateNoteInput{
				State: task.State, Location: task.Location, SessionID: task.SessionID,
			})
		}
	}
	return ""
}
