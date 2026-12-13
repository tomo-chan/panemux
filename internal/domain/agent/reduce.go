package agent

import "slices"

// Reduce folds obs into prev: of each source the newest evidence is kept,
// and the state is decided from what is kept. The evidence of one source
// replaces its older evidence whatever order it arrives in, and arriving
// twice changes nothing, so the result depends only on the evidence, not on
// how it was split into observations. A prev with another key is not folded
// into: its evidence is about another session.
//
// The order of trust:
//
//   - A process that exited makes the session stop, since it exited.
//   - Otherwise the state file decides: busy, waiting, idle, no session yet
//     (run) or a status this build does not know (unknown).
//   - A hook only turns a busy session into one waiting for what the hook
//     asks: the state file still says the turn runs while it waits.
//   - Without a state file the session is unknown.
func Reduce(prev Agent, obs Observation) Agent {
	evidence := slices.Clone(prev.Evidence)
	if prev.Key != obs.Key {
		evidence = nil
	}
	for _, e := range obs.Evidence {
		i := slices.IndexFunc(evidence, func(old Evidence) bool { return old.Source == e.Source })
		switch {
		case i < 0:
			evidence = append(evidence, e)
		case e.newer(evidence[i]):
			evidence[i] = e
		}
	}
	slices.SortFunc(evidence, func(a, b Evidence) int { return int(a.Source) - int(b.Source) })
	a := decide(obs.Key, evidence)
	a.Key, a.Evidence = obs.Key, evidence
	return a
}

// Observation is evidence about one session.
type Observation struct {
	Key      Key
	Evidence []Evidence
}

func decide(key Key, evidence []Evidence) Agent {
	of := func(s Source) (Evidence, bool) {
		i := slices.IndexFunc(evidence, func(e Evidence) bool { return e.Source == s })
		if i < 0 {
			return Evidence{}, false
		}
		return evidence[i], true
	}
	if proc, ok := of(SourceProcess); ok && proc.Reading == ReadingExited {
		return Agent{State: StateStop, Since: proc.Since}
	}
	file, ok := of(SourceStateFile)
	if !ok {
		return Agent{State: StateUnknown}
	}
	switch file.Reading {
	case ReadingBusy:
		if hook, ok := of(SourceHook); ok && hook.Reading == ReadingWaiting {
			return waiting(key, hook)
		}
		return Agent{State: StateBusy, Since: file.Since}
	case ReadingWaiting:
		return waiting(key, file)
	case ReadingIdle:
		return Agent{State: StateIdle, Since: file.Since}
	case ReadingNoSession:
		return Agent{State: StateRun, Since: file.Since}
	default:
		return Agent{State: StateUnknown, Since: file.Since}
	}
}

func waiting(key Key, e Evidence) Agent {
	return Agent{
		State: StateWait, Since: e.Since, WaitingFor: e.WaitingFor,
		WaitID: WaitSignature(key, e.WaitStart, e.WaitKind),
	}
}
