package tasks

import (
	"panemux/internal/agent"
	"panemux/internal/app"
	domainagent "panemux/internal/domain/agent"
	"panemux/internal/ports"
)

// The task observation values live in internal/domain/agent and the use
// cases in internal/app. These aliases are the API compatibility surface
// that remains in this package until the API is split.

type State = domainagent.State

const (
	StateBusy    = domainagent.StateBusy
	StateWait    = domainagent.StateWait
	StateIdle    = domainagent.StateIdle
	StateRun     = domainagent.StateRun
	StateUnknown = domainagent.StateUnknown
	StateStop    = domainagent.StateStop
)

// Agent kinds.
const (
	AgentClaude = string(agent.Claude)
	AgentCodex  = string(agent.Codex)
	AgentDevin  = string(agent.Devin)
)

type LocationKind = domainagent.LocationKind
type Location = domainagent.Location

const (
	LocationTmux    = domainagent.LocationTmux
	LocationOutside = domainagent.LocationOutside
	LocationNone    = domainagent.LocationNone
	LocationDaemon  = domainagent.LocationDaemon
)

type Task = domainagent.Task
type LogVersion = domainagent.LogVersion
type UnreadableReason = domainagent.UnreadableReason

const (
	UnreadableNotJSON          = domainagent.UnreadableNotJSON
	UnreadableInvalidPID       = domainagent.UnreadableInvalidPID
	UnreadableInvalidSessionID = domainagent.UnreadableInvalidSessionID
)

type UnreadableStateFile = domainagent.UnreadableStateFile
type AvailabilityStatus = domainagent.AvailabilityStatus
type AvailabilityReason = domainagent.AvailabilityReason
type Availability = domainagent.Availability

const (
	Available           = domainagent.Available
	Degraded            = domainagent.Degraded
	Unavailable         = domainagent.Unavailable
	AvailabilityUnknown = domainagent.AvailabilityUnknown

	ReasonCLIMissing         = domainagent.ReasonCLIMissing
	ReasonUnknownFormat      = domainagent.ReasonUnknownFormat
	ReasonNotProbed          = domainagent.ReasonNotProbed
	ReasonProbeFailed        = domainagent.ReasonProbeFailed
	ReasonAuthMissing        = domainagent.ReasonAuthMissing
	ReasonSessionInfoMissing = domainagent.ReasonSessionInfoMissing
)

type HostStatus = domainagent.HostStatus
type HostResult = domainagent.HostResult
type BoardAgent = domainagent.BoardAgent
type Snapshot = domainagent.Snapshot

const (
	HostOK         = domainagent.HostOK
	HostError      = domainagent.HostError
	HostConnecting = domainagent.HostConnecting
)

type AgentInfo = app.AgentInfo
type AgentNotes = app.AgentNotes
type TaskAction = app.TaskAction
type TaskActions = app.TaskActions

// Agents is every registered agent, in registry order.
func Agents() []AgentInfo { return app.Agents(agent.Registrations()) }

// StateNote is what the task's agent says its state means, "" when it says
// nothing about it.
func StateNote(task Task) string { return app.StateNote(agent.Registrations(), task) }

type Summary = ports.Summary
type SummarizeFunc = ports.SummarizeFunc
type SummaryState = app.SummaryState

const (
	SummaryPending    = app.SummaryPending
	SummaryReady      = app.SummaryReady
	SummaryFailed     = app.SummaryFailed
	SummaryUnreadable = app.SummaryUnreadable
)

type SummaryView = app.SummaryView

var ErrNoSummaryTask = app.ErrNoSummaryTask
var ErrInvalidSummary = ports.ErrInvalidSummary
var ErrInvalidWait = app.ErrInvalidWait
var ErrTaskNotFound = app.ErrTaskNotFound
var ErrHostUnavailable = app.ErrHostUnavailable
var ErrUnknownHost = app.ErrUnknownHost
