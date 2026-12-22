package app

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	domainagent "panemux/internal/domain/agent"
	"panemux/internal/ports"
)

// summaryAdapters is every summary source and runner the integrated drivers
// register, in registry order. A task is summarized by its own agent's
// runner; no other agent's CLI stands in for it. The application receives the
// ports from the registry and does not enumerate vendor packages itself.
// TestSummaryAdapters_MatchTheRegistry keeps this list and the registry's
// declarations in step.
func summaryAdapters(registrations []ports.AgentRegistration) []registeredSummary {
	var out []registeredSummary
	for _, registration := range registrations {
		if registration.SummarySource != nil && registration.SummaryRunner != nil {
			out = append(out, registeredSummary{
				id:     domainagent.ID(registration.ID),
				source: summarySourcePortAdapter{driver: registration.SummarySource},
				runner: summaryRunnerPortAdapter{driver: registration.SummaryRunner},
			})
		}
	}
	return out
}

type registeredSummary struct {
	source summarySource
	runner summaryRunner
	id     domainagent.ID
}

// summarySource is an agent's part of reading a session's conversation on
// the host the session ran on. The task board defines it in its own terms;
// internal/agent only declares that an agent can be summarized.
type summarySource interface {
	// validSessionID reports whether id names a session of the agent that
	// can be summarized. Nothing else is ever put in a script.
	validSessionID(id string) bool
	// logScript is the fixed script that prints the session's log, run on
	// its host. log is the version the collection listed, which a source
	// may hold the read to; it returns ErrInvalidSummary for an ID
	// validSessionID refuses.
	logScript(sessionID string, log LogVersion) (string, error)
	// excerpt is what the runner is given from the script's output. ok is
	// false when the log holds nothing the source understands (unreadable);
	// an error is a log it could not read at all.
	excerpt(out []byte, sessionID string) (excerpt string, ok bool, err error)
	// version names how the excerpt is made. "" is the version every
	// source started at; raise it to anything else when a change would
	// make an earlier excerpt of the same log differ.
	version() string
}

// summaryRunner is an agent's part of summarizing an excerpt on the panemux
// host, with that agent's own CLI, authentication and settings.
type summaryRunner interface {
	// version names what, besides the excerpt, decides the answer: the
	// instruction, and the model and system prompt where they are set.
	version() string
	// unexpectedModelWarning is the server log line, after "task summaries: ",
	// for an answer that came from model rather than the one the runner
	// asked for; "" logs nothing. It names the model and nothing the agent
	// said.
	unexpectedModelWarning(model string) string
	newSummarizer() SummarizeFunc
}

// summarySourcePortAdapter and summaryRunnerPortAdapter expose a ports
// driver through the core's summary contracts. As with launch and resume,
// the core contracts' unexported method names cannot be implemented from
// another package; these adapters only translate methods.
type summarySourcePortAdapter struct{ driver ports.SummarySource }

func (a summarySourcePortAdapter) validSessionID(id string) bool {
	return a.driver.ValidSummarySessionID(id)
}
func (a summarySourcePortAdapter) logScript(sessionID string, log LogVersion) (string, error) {
	return a.driver.LogScript(sessionID, log) //nolint:wrapcheck // transparent driver adapter
}
func (a summarySourcePortAdapter) excerpt(out []byte, sessionID string) (string, bool, error) {
	return a.driver.Excerpt(out, sessionID) //nolint:wrapcheck // transparent driver adapter
}
func (a summarySourcePortAdapter) version() string { return a.driver.SourceVersion() }

type summaryRunnerPortAdapter struct{ driver ports.SummaryRunner }

func (a summaryRunnerPortAdapter) version() string { return a.driver.RunnerVersion() }
func (a summaryRunnerPortAdapter) unexpectedModelWarning(model string) string {
	return a.driver.UnexpectedModelWarning(model)
}
func (a summaryRunnerPortAdapter) newSummarizer() SummarizeFunc { return a.driver.NewSummarizer() }

// summaryPlanned is the summary adapters in registration order, checked
// against the registrations they were derived from.
type summaryPlanned struct {
	adapters map[domainagent.ID]registeredSummary
	order    []domainagent.ID
}

// newSummaryPlan checks regs against registrations: each is registered once,
// under a registered agent, with a source and a runner, and every
// registration carrying the summary ports has one.
func newSummaryPlan(registrations []ports.AgentRegistration, regs []registeredSummary) (summaryPlanned, error) {
	known := map[domainagent.ID]bool{}
	for _, registration := range registrations {
		known[domainagent.ID(registration.ID)] = true
	}
	plan := summaryPlanned{adapters: map[domainagent.ID]registeredSummary{}}
	for _, r := range regs {
		registration, registered := registrationByID(registrations, r.id)
		switch {
		case !known[r.id]:
			return summaryPlanned{}, fmt.Errorf("summary adapter %q is not registered in the agent registry", r.id)
		case registered && registration.SummarySource == nil:
			return summaryPlanned{}, fmt.Errorf("summary adapter %q does not declare summary in the agent registry", r.id)
		case plan.adapters[r.id].source != nil:
			return summaryPlanned{}, fmt.Errorf("summary adapter %q is registered twice", r.id)
		case r.source == nil:
			return summaryPlanned{}, fmt.Errorf("summary adapter %q has no source", r.id)
		case r.runner == nil:
			return summaryPlanned{}, fmt.Errorf("summary adapter %q has no runner", r.id)
		}
		plan.adapters[r.id] = r
		plan.order = append(plan.order, r.id)
	}
	for _, registration := range registrations {
		id := domainagent.ID(registration.ID)
		if registration.SummarySource != nil && plan.adapters[id].source == nil {
			return summaryPlanned{}, fmt.Errorf("agent %q declares summary but has no summary adapter", id)
		}
	}
	return plan, nil
}

// lookup is the adapter of the agent named name, if it has one.
func (p summaryPlanned) lookup(name string) (registeredSummary, bool) {
	r, ok := p.adapters[domainagent.ID(name)]
	return r, ok
}

// summarizable reports whether a task of agentName with sessionID can be
// summarized: its agent has an adapter, and the adapter accepts the ID.
func (p summaryPlanned) summarizable(agentName, sessionID string) bool {
	r, ok := p.lookup(agentName)
	return ok && r.source.validSessionID(sessionID)
}

// validateStoredSession is the source-specific validation a summary store
// needs: unknown for an agent with no source, and that source's answer for
// one it has. The store applies the generic stored-value shape first.
func (p summaryPlanned) validateStoredSession(agentName, sessionID string) ports.SummarySessionValidation {
	r, ok := p.lookup(agentName)
	if !ok {
		return ports.SummarySessionUnknown
	}
	if !r.source.validSessionID(sessionID) {
		return ports.SummarySessionInvalid
	}
	return ports.SummarySessionValid
}

// summaryPipelineVersion names what every agent's summaries share: how the
// answer is handled. Raise it when a change there would make an earlier
// summary of the same conversation differ; an adapter's own changes raise
// its source's or runner's version instead. A summary made by another
// version is shown but never current.
const summaryPipelineVersion = 1

// summarizerVersion identifies agentName's summarizer: what, besides the
// conversation, decides its answer. It is "" for an agent with no adapter.
func (p summaryPlanned) summarizerVersion(agentName string) string {
	r, ok := p.lookup(agentName)
	if !ok {
		return ""
	}
	// A source still at its first version adds nothing, so the summaries
	// saved before the adapters existed keep their versions.
	instruction := r.runner.version()
	if v := r.source.version(); v != "" {
		instruction = v + "\x00" + instruction
	}
	sum := sha256.Sum256(fmt.Appendf(nil, "%d\x00%s\x00%s\x00%s",
		summaryPipelineVersion, agentName, instruction, summarySchema))
	return hex.EncodeToString(sum[:])
}

// summaryInputHash identifies what agentName's summarizer is given: the
// excerpt, and the summarizer itself. Two equal hashes would get the same
// answer.
func (p summaryPlanned) summaryInputHash(agentName, excerpt string) string {
	sum := sha256.Sum256([]byte(p.summarizerVersion(agentName) + "\x00" + excerpt))
	return hex.EncodeToString(sum[:])
}
