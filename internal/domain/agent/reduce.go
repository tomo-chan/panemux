package agent

import "slices"

// Reduce decides the session obs is about from its evidence. Of each source
// the newest evidence holds (see Evidence.newer), so the order the evidence
// is listed in, and evidence listed twice, do not change the result.
//
// One observation carries all of a session's evidence and decides it alone.
// Folding a later observation into an earlier agent needs rules for taking
// evidence back (a hook's wait must not outlive its turn); a previous agent
// is taken as an argument when the first caller that folds, the host-side
// change notifications, brings those rules.
//
// The order of trust:
//
//   - A process that exited makes the session stop, since it exited.
//   - Otherwise the state file decides: busy, waiting, idle, no session yet
//     (run) or a status this build does not know (unknown).
//   - A hook only turns a busy session into one waiting for what the hook
//     asks: the state file still says the turn runs while it waits.
//   - Without a state file the session is unknown.
func Reduce(obs Observation) Agent {
	var evidence []Evidence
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
