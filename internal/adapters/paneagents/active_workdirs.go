// Package paneagents is the agent-observation adapter that interprets a
// pane's neutral process snapshot. It applies composition-supplied
// interactive-agent matching and dispatches registered workdir resolvers;
// terminal sessions only gather the snapshot.
package paneagents

import (
	"log"
	"sort"

	"panemux/internal/ports"
)

// InteractiveSessionMatcher is composition's answer to whether an untrusted
// process command starts an interactive agent session. It returns the plain
// registration ID so this package does not import the registry.
type InteractiveSessionMatcher func(command string) (id string, ok bool)

// Resolver resolves pane working directories through the registered agents'
// workdir capabilities. Composition supplies the interactive-session rule and
// registrations; the zero resolver matches no agent.
type Resolver struct {
	interactiveSessions InteractiveSessionMatcher
	registrations       []ports.AgentRegistration
}

// NewResolver composes pane agent observation from registry-derived behavior
// without making this package import the registry or driver catalog.
func NewResolver(
	interactiveSessions InteractiveSessionMatcher,
	registrations []ports.AgentRegistration,
) Resolver {
	return Resolver{
		interactiveSessions: interactiveSessions,
		registrations:       append([]ports.AgentRegistration(nil), registrations...),
	}
}

// ResolveActiveWorkdirs returns every distinct working directory currently in
// play for the newest active interactive-agent descendant process, including
// worktrees only visited by delegated subagents. It returns an empty slice
// when no such process exists.
func (r Resolver) ResolveActiveWorkdirs(observation ports.ActiveWorkdirObservation) ([]string, error) {
	logScope := observation.LogScope
	resolveBaseCWD := lazyBaseCWD(observation)
	if logScope != "" {
		resolved, err := resolveBaseCWD()
		if err != nil {
			return nil, err //nolint:wrapcheck // preserve the terminal lookup error
		}
		log.Printf(
			"%s resolving active workdirs from base_cwd=%q root_pid=%d",
			logScope, resolved, observation.RootPID,
		)
	}

	agentProc, agentID, ok := r.newestInteractiveAgentDescendant(observation.Processes, observation.RootPID)
	if !ok {
		if logScope != "" {
			log.Printf("%s no interactive agent process found beneath root_pid=%d", logScope, observation.RootPID)
		}
		return nil, nil
	}
	if logScope != "" {
		log.Printf("%s selected interactive agent pid=%d command=%q", logScope, agentProc.PID, agentProc.Command)
	}

	resolvedBaseCWD, err := resolveBaseCWD()
	if err != nil {
		return nil, err //nolint:wrapcheck // preserve the terminal lookup error
	}
	return r.resolveMatchedActiveWorkdirs(observation, agentProc.PID, agentID, resolvedBaseCWD, logScope)
}

func lazyBaseCWD(observation ports.ActiveWorkdirObservation) func() (string, error) {
	baseCWD := observation.BaseCWD
	baseResolved := observation.BaseCWDOf == nil
	return func() (string, error) {
		if baseResolved {
			return baseCWD, nil
		}
		resolved, err := observation.BaseCWDOf()
		if err != nil {
			return "", err //nolint:wrapcheck // preserve the terminal lookup error
		}
		baseCWD = resolved
		baseResolved = true
		return baseCWD, nil
	}
}

func (r Resolver) resolveMatchedActiveWorkdirs(
	observation ports.ActiveWorkdirObservation,
	agentPID int,
	agentID string,
	baseCWD string,
	logScope string,
) ([]string, error) {
	sessionCWDs, sessionErr := r.interactiveAgentSessionCWDs(observation, agentID, agentPID)
	if sessionErr == nil && len(sessionCWDs) > 0 {
		if logScope != "" {
			log.Printf("%s resolved active workdirs from interactive agent session data: %q", logScope, sessionCWDs)
		}
		return sessionCWDs, nil
	} else if sessionErr != nil {
		if logScope != "" {
			log.Printf("%s interactive agent session workdir lookup failed: %v", logScope, sessionErr)
		}
	} else if logScope != "" {
		log.Printf("%s no interactive agent session workdir found; falling back to descendant cwd scan", logScope)
	}

	cwd := descendantCWDFallback(observation, agentPID, baseCWD)
	if cwd == "" {
		if logScope != "" {
			log.Printf("%s descendant cwd scan found no override; keeping base_cwd=%q", logScope, baseCWD)
		}
		return nil, nil
	}
	if logScope != "" {
		log.Printf("%s descendant cwd scan selected %q", logScope, cwd)
	}
	return []string{cwd}, nil
}

func (r Resolver) newestInteractiveAgentDescendant(
	processes []ports.PaneProcess,
	rootPID int,
) (ports.PaneProcess, string, bool) {
	return newestMatchingDescendant(processes, rootPID, r.matchInteractiveSession)
}

func newestMatchingDescendant(
	processes []ports.PaneProcess,
	rootPID int,
	match func(string) (string, bool),
) (ports.PaneProcess, string, bool) {
	children := childProcessMap(processes)
	stack := append([]ports.PaneProcess(nil), children[rootPID]...)
	matched := ports.PaneProcess{}
	matchedID := ""
	ok := false

	if proc, found := processByPID(processes, rootPID); found {
		if id, matches := match(proc.Command); matches {
			matched = proc
			matchedID = id
			ok = true
		}
	}

	for len(stack) > 0 {
		proc := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		stack = append(stack, children[proc.PID]...)

		if id, matches := match(proc.Command); matches {
			// Workdir detection is
			// equivalent outright rather than merely unreachable: the guard's
			// only writes are `matched = proc`, `matchedID = id` and
			// `ok = true`, so on an equal PID `>=` assigns the process and ID
			// already there. No other return value exists for it to change.
			// Issue #190.
			//mutation:exempt[CONDITIONALS_BOUNDARY] equivalent — on an equal PID the guard reassigns the same values
			if !ok || proc.PID > matched.PID {
				matched = proc
				matchedID = id
				ok = true
			}
		}
	}

	return matched, matchedID, ok
}

func childProcessMap(processes []ports.PaneProcess) map[int][]ports.PaneProcess {
	children := make(map[int][]ports.PaneProcess)
	for _, proc := range processes {
		children[proc.PPID] = append(children[proc.PPID], proc)
	}
	return children
}

func descendantPIDs(processes []ports.PaneProcess, rootPID int) []int {
	children := childProcessMap(processes)
	stack := append([]ports.PaneProcess(nil), children[rootPID]...)
	ids := []int{rootPID}

	for len(stack) > 0 {
		proc := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		stack = append(stack, children[proc.PID]...)
		ids = append(ids, proc.PID)
	}

	return ids
}

// descendantCWDFallback is the single-directory descendant-process scan used
// when no agent session data resolves. A descendant cwd different from the
// pane base wins; otherwise the agent process's own cwd is the answer.
func descendantCWDFallback(observation ports.ActiveWorkdirObservation, agentPID int, baseCWD string) string {
	candidatePIDs := descendantPIDs(observation.Processes, agentPID)
	sort.Slice(candidatePIDs, func(i, j int) bool {
		//mutation:exempt[CONDITIONALS_BOUNDARY] equivalent — equal PIDs are the same integer in this slice
		return candidatePIDs[i] > candidatePIDs[j]
	})

	var agentCWD string
	for _, pid := range candidatePIDs {
		cwd, err := observation.CWDOf(pid)
		if err != nil || cwd == "" {
			continue
		}

		if pid == agentPID {
			agentCWD = cwd
		}
		if cwd != baseCWD {
			if observation.LogScope != "" {
				log.Printf("%s descendant cwd candidate pid=%d cwd=%q", observation.LogScope, pid, cwd)
			}
			return cwd
		}
	}

	if agentCWD != "" {
		return agentCWD
	}
	return ""
}

func (r Resolver) interactiveAgentSessionCWDs(
	observation ports.ActiveWorkdirObservation,
	id string,
	agentPID int,
) ([]string, error) {
	return r.resolveSessionWorkdirs(observation.Host, id, agentPID)
}

func processByPID(processes []ports.PaneProcess, pid int) (ports.PaneProcess, bool) {
	for _, proc := range processes {
		if proc.PID == pid {
			return proc, true
		}
	}
	return ports.PaneProcess{}, false
}

// isInteractiveAgentCommand reports whether command is the session of an
// agent that declares workdir, by the Task rule the task board uses.
func (r Resolver) isInteractiveAgentCommand(command string) bool {
	_, ok := r.matchInteractiveSession(command)
	return ok
}

func (r Resolver) matchInteractiveSession(command string) (string, bool) {
	if r.interactiveSessions == nil {
		return "", false
	}
	return r.interactiveSessions(command)
}

// workdirResolver is the resolver the agent's driver registered, nil when the
// agent has no workdir capability. The registry rejects a declaration and
// resolver that disagree when it is built.
func (r Resolver) workdirResolver(id string) ports.WorkdirResolver {
	for _, registration := range r.registrations {
		if registration.ID == id && registration.Workdir {
			return registration.WorkdirResolver
		}
	}
	return nil
}

// resolveSessionWorkdirs is the working directories of the session id's
// process pid runs, none when the agent has no resolver or the session is not
// found. The adapter owns dispatch only; what any file, process, or database
// row means stays inside the driver behind the port.
func (r Resolver) resolveSessionWorkdirs(h ports.WorkdirHost, id string, pid int) ([]string, error) {
	resolver := r.workdirResolver(id)
	if resolver == nil {
		return nil, nil
	}
	sess, ok, err := resolver.Locate(h, pid)
	if err != nil || !ok {
		return nil, err //nolint:wrapcheck // preserve the driver lookup error
	}
	return resolver.Workdirs(h, sess) //nolint:wrapcheck // preserve the driver resolution error
}
