package agent

import (
	"fmt"

	"panemux/internal/adapters/drivers"
	"panemux/internal/ports"
)

// The registered agent IDs. These constants remain the public IDs records,
// task IDs and the API carry; the registrations behind them live with the
// driver composition under internal/adapters/drivers.
const (
	Claude    ID = "claude"
	Codex     ID = "codex"
	Cursor    ID = "cursor"
	Devin     ID = "devin"
	Gemini    ID = "gemini"
	GrokBuild ID = "grok-build"
	OpenCode  ID = "opencode"
)

// registeredEntry is one registry row: the definition derived from a
// registration, plus the registration itself when it carries driver ports.
type registeredEntry struct {
	driver       *ports.AgentRegistration
	definition   Definition
	registration ports.AgentRegistration
}

// registered is the whole registry, composed under internal/adapters/drivers
// in matching order: the first Board rule that matches a process names its
// type. The registry consumes the registrations through ports and does not
// enumerate the vendor packages itself.
func registered() []Definition {
	return definitionsOf(registeredEntries())
}

func registeredEntries() []registeredEntry {
	registrations := drivers.Registrations()
	entries := make([]registeredEntry, 0, len(registrations))
	for _, registration := range registrations {
		entries = append(entries, registrationEntry(registration))
	}
	return entries
}

func definitionsOf(entries []registeredEntry) []Definition {
	defs := make([]Definition, 0, len(entries))
	for _, entry := range entries {
		defs = append(defs, entry.definition)
	}
	return defs
}

// registrationEntry derives a registry definition from the capabilities a
// registration carries. A capability cannot be declared without its port, or
// left implemented but undeclared, because the declaration is derived here.
func registrationEntry(registration ports.AgentRegistration) registeredEntry {
	if (registration.SummarySource == nil) != (registration.SummaryRunner == nil) {
		panic(fmt.Sprintf("agent registry: driver %q has only half of its summary capability", registration.ID))
	}
	if registration.Workdir != (registration.WorkdirResolver != nil) {
		panic(fmt.Sprintf("agent registry: driver %q has a mismatched workdir declaration and resolver", registration.ID))
	}
	d := Definition{
		ID: ID(registration.ID), DisplayName: registration.DisplayName,
		Aliases: append([]string(nil), registration.Aliases...),
		Detection: Detection{
			Board: boardRule(registration.Board),
			Task:  taskRule(registration.Task),
		},
	}
	add := func(c Capability) { d.Capabilities = append(d.Capabilities, c) }
	if registration.Board != nil || registration.Task != nil {
		add(Detect)
	}
	if registration.Collection != nil {
		add(Collect)
	}
	if registration.Launch != nil {
		add(Launch)
	}
	if registration.Resume != nil {
		add(Resume)
	}
	if registration.Workdir {
		add(Workdir)
	}
	if registration.SummarySource != nil {
		add(Summary)
	}
	if registration.Board != nil {
		add(Board)
	}
	return registeredEntry{
		definition:   d,
		driver:       operationalRegistration(registration),
		registration: cloneAgentRegistration(registration),
	}
}

// operationalRegistration keeps the registration for the task application
// when it carries a driver port. A Board-only registration has no driver
// operation for the application to consume.
func operationalRegistration(registration ports.AgentRegistration) *ports.AgentRegistration {
	noDriverPort := registration.Collection == nil && registration.Launch == nil && registration.Resume == nil &&
		registration.SummarySource == nil && registration.SummaryRunner == nil && registration.WorkdirResolver == nil
	if noDriverPort {
		return nil
	}

	clone := cloneAgentRegistration(registration)
	return &clone
}

func boardRule(rule *ports.BoardProcessRule) *ProcessRule {
	if rule == nil {
		return nil
	}
	return &ProcessRule{
		Patterns:      append([]string(nil), rule.Patterns...),
		Interactive:   rule.Interactive,
		ExcludeTokens: append([]string(nil), rule.ExcludeTokens...),
		VerifiedWith:  rule.VerifiedWith, UnknownArgs: Accept,
	}
}

func taskRule(rule *ports.TaskProcessRule) *TaskRule {
	if rule == nil {
		return nil
	}
	return &TaskRule{
		Process: rule.Process, Interactive: rule.Interactive,
		CaseSensitiveNames: rule.CaseSensitiveNames, VerifiedWith: rule.VerifiedWith, UnknownArgs: Accept,
	}
}

// Registrations are every agent registration in registry order, including
// board-only agents. Observation composition needs the board-only process
// hints as well as the driver ports; callers that need only operational
// drivers use DriverRegistrations.
func Registrations() []ports.AgentRegistration {
	out := make([]ports.AgentRegistration, 0, len(defaultEntries))
	for _, entry := range defaultEntries {
		out = append(out, cloneAgentRegistration(entry.registration))
	}
	return out
}

// DriverRegistrations are the integrated drivers in registry order. The task
// application receives these ports rather than enumerating vendor packages itself.
func DriverRegistrations() []ports.AgentRegistration {
	var out []ports.AgentRegistration
	for _, entry := range defaultEntries {
		if entry.driver != nil {
			out = append(out, cloneAgentRegistration(*entry.driver))
		}
	}
	return out
}

func cloneAgentRegistration(r ports.AgentRegistration) ports.AgentRegistration {
	r.Aliases = append([]string(nil), r.Aliases...)
	if r.Board != nil {
		board := *r.Board
		board.Patterns = append([]string(nil), board.Patterns...)
		board.ExcludeTokens = append([]string(nil), board.ExcludeTokens...)
		r.Board = &board
	}
	if r.Task != nil {
		task := *r.Task
		r.Task = &task
	}
	return r
}

type registry struct {
	byID  map[ID]int
	names map[string]ID
	defs  []Definition
}

// defaultEntries and defaultRegistry are built when the package loads, so an
// invalid registration stops panemux at startup and fails every test that
// imports this package. Keeping the entries also keeps one driver instance
// behind both the registry declarations and the ports the task application
// receives.
var (
	defaultEntries  = registeredEntries()
	defaultRegistry = newRegistry(definitionsOf(defaultEntries))
)

func newRegistry(defs []Definition) *registry {
	if err := Validate(defs); err != nil {
		panic(fmt.Sprintf("agent registry: %v", err))
	}
	r := &registry{defs: defs, byID: map[ID]int{}, names: map[string]ID{}}
	for i, d := range defs {
		r.byID[d.ID] = i
		r.names[string(d.ID)] = d.ID
		for _, alias := range d.Aliases {
			r.names[alias] = d.ID
		}
	}
	return r
}

// All returns every registered agent in registration order. The result is a
// copy the caller may change.
func All() []Definition {
	out := make([]Definition, len(defaultRegistry.defs))
	for i, d := range defaultRegistry.defs {
		out[i] = d.clone()
	}
	return out
}

// Lookup returns the agent registered under id. An alias is not an ID.
func Lookup(id ID) (Definition, bool) {
	i, ok := defaultRegistry.byID[id]
	if !ok {
		return Definition{}, false
	}
	return defaultRegistry.defs[i].clone(), true
}

// Resolve returns the ID that name refers to, by ID or alias, exactly.
func Resolve(name string) (ID, bool) {
	id, ok := defaultRegistry.names[name]
	return id, ok
}

// MatchBoardProcess returns the first agent whose Board rule matches command.
func MatchBoardProcess(command string) (Definition, bool) {
	return matchRule(command, func(d Detection) *ProcessRule { return d.Board })
}

// MatchInteractiveSession returns the agent whose session command is, by the
// Task rule the task board lists sessions with, among the agents that declare
// workdir: a pane finds its agent this way.
func MatchInteractiveSession(command string) (Definition, bool) {
	return defaultRegistry.matchInteractiveSession(command, "")
}

func (r *registry) matchInteractiveSession(command, executable string, exactArgv ...[]string) (Definition, bool) {
	for _, d := range r.defs {
		// As in match, the first agent whose program matches decides: a
		// headless run of it is no agent's session.
		if t := d.Detection.Task; t != nil && d.Has(Workdir) && t.Process(command, executable, exactArgv...) {
			if !t.IsInteractive(command, executable, exactArgv...) {
				return Definition{}, false
			}
			return d.clone(), true
		}
	}
	return Definition{}, false
}

func matchRule(command string, rule func(Detection) *ProcessRule) (Definition, bool) {
	return defaultRegistry.match(command, rule)
}

func (r *registry) match(command string, rule func(Detection) *ProcessRule) (Definition, bool) {
	for _, d := range r.defs {
		// The first agent whose program matches decides: an exclude token
		// makes the process no agent's, rather than a later agent's whose
		// patterns overlap.
		if pr := rule(d.Detection); pr != nil && pr.MatchBinary(command) {
			if !pr.Match(command) {
				return Definition{}, false
			}
			return d.clone(), true
		}
	}
	return Definition{}, false
}

// clone copies d deeply, so nothing a caller does to it reaches the registry.
func (d Definition) clone() Definition {
	d.Aliases = append([]string(nil), d.Aliases...)
	d.Capabilities = append([]Capability(nil), d.Capabilities...)
	d.Detection.Board = d.Detection.Board.clone()
	if d.Detection.Task != nil {
		task := *d.Detection.Task
		d.Detection.Task = &task
	}
	return d
}

func (r *ProcessRule) clone() *ProcessRule {
	if r == nil {
		return nil
	}
	c := *r
	c.Patterns = append([]string(nil), r.Patterns...)
	c.ExcludeTokens = append([]string(nil), r.ExcludeTokens...)
	return &c
}
