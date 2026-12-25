package agent

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var key = Key{Host: "h", Vendor: "codex", SessionID: "s"}

func running() Evidence {
	return Evidence{Source: SourceProcess, Reading: ReadingRunning, Observed: 10}
}

func file(r Reading, since int64) Evidence {
	return Evidence{Source: SourceStateFile, Reading: r, Since: since, Observed: 10}
}

func TestReduce_DecidesTheStateByTheOrderOfTrust(t *testing.T) {
	question := Evidence{
		Source: SourceStateFile, Reading: ReadingWaiting, Observed: 10, Since: 5,
		WaitingFor: "a question", WaitStart: 4, WaitKind: "ask",
	}
	permission := Evidence{
		Source: SourceHook, Reading: ReadingWaiting, Observed: 10, Since: 7,
		WaitingFor: "a permission", WaitStart: 7, WaitKind: "permission",
	}
	cases := []struct {
		name     string
		want     *Agent
		evidence []Evidence
	}{
		{"busy", &Agent{State: StateBusy, Since: 3}, []Evidence{running(), file(ReadingBusy, 3)}},
		{"idle", &Agent{State: StateIdle, Since: 3}, []Evidence{running(), file(ReadingIdle, 3)}},
		{"no session yet", &Agent{State: StateRun}, []Evidence{running(), file(ReadingNoSession, 0)}},
		{"unrecognized keeps its since", &Agent{State: StateUnknown, Since: 3},
			[]Evidence{running(), file(ReadingUnrecognized, 3)}},
		{"no state file", &Agent{State: StateUnknown}, []Evidence{running()}},
		{"no evidence at all", &Agent{State: StateUnknown}, nil},
		{"state file waits", &Agent{
			State: StateWait, Since: 5, WaitingFor: "a question", WaitID: WaitSignature(key, 4, "ask"),
		}, []Evidence{running(), question}},
		{"hook turns busy into its wait", &Agent{
			State: StateWait, Since: 7, WaitingFor: "a permission", WaitID: WaitSignature(key, 7, "permission"),
		}, []Evidence{running(), file(ReadingBusy, 3), permission}},
		{"state file's wait wins over the hook's", &Agent{
			State: StateWait, Since: 5, WaitingFor: "a question", WaitID: WaitSignature(key, 4, "ask"),
		}, []Evidence{running(), question, permission}},
		{"hook does not wake an idle session", &Agent{State: StateIdle, Since: 3},
			[]Evidence{running(), file(ReadingIdle, 3), permission}},
		{"hook does not decide without a state file", &Agent{State: StateUnknown},
			[]Evidence{running(), permission}},
		{"an exited process stops the session whatever the file says", &Agent{State: StateStop, Since: 9},
			[]Evidence{
				{Source: SourceProcess, Reading: ReadingExited, Since: 9, Observed: 10}, file(ReadingBusy, 3), permission,
			}},
		{"a wait without a start has no wait ID", &Agent{State: StateWait, WaitingFor: "x"},
			[]Evidence{running(), {Source: SourceStateFile, Reading: ReadingWaiting, WaitingFor: "x", Observed: 10}}},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			got := Reduce(Agent{}, SessionObservation{Key: key, Evidence: tt.evidence})
			got.Evidence = nil
			want := *tt.want
			want.Key = key
			assert.Equal(t, want, got)
		})
	}
}

func TestReduce_LaterEvidenceOfASourceReplacesTheEarlier(t *testing.T) {
	idle := file(ReadingIdle, 8)
	idle.Observed = 20
	stale := file(ReadingBusy, 3)
	stale.Observed = 5
	got := Reduce(Agent{}, SessionObservation{Key: key, Evidence: []Evidence{running(), idle, stale}})
	assert.Equal(t, StateIdle, got.State, "evidence observed before another of its source does not hold")
	assert.Equal(t, int64(8), got.Since)
}

// A process seen running and exited at the same time has exited, whichever
// is listed first.
func TestReduce_AnExitObservedWithARunWins(t *testing.T) {
	exited := Evidence{Source: SourceProcess, Reading: ReadingExited, Since: 9, Observed: 10}
	for _, evidence := range [][]Evidence{
		{running(), exited, file(ReadingBusy, 3)},
		{exited, running(), file(ReadingBusy, 3)},
	} {
		got := Reduce(Agent{}, SessionObservation{Key: key, Evidence: evidence})
		assert.Equal(t, StateStop, got.State)
		assert.Equal(t, int64(9), got.Since)
	}
}

// One observation decides the same agent whatever order its evidence is
// listed in and whichever pieces are listed more than once.
func TestReduce_OrderAndRepetitionWithinAnObservationDoNotMatter(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // a fixed seed makes the property test repeatable
	readings := []Reading{
		ReadingBusy, ReadingWaiting, ReadingIdle, ReadingNoSession, ReadingUnrecognized, ReadingRunning, ReadingExited,
	}
	random := func() Evidence {
		return Evidence{
			Source:     Source(1 + rng.IntN(3)),
			Reading:    readings[rng.IntN(len(readings))],
			Observed:   rng.Int64N(4),
			Since:      rng.Int64N(4),
			WaitStart:  rng.Int64N(3),
			WaitKind:   []string{"", "a", "b"}[rng.IntN(3)],
			WaitingFor: []string{"", "x"}[rng.IntN(2)],
		}
	}
	for range 2000 {
		all := make([]Evidence, rng.IntN(6))
		for i := range all {
			all[i] = random()
		}
		want := Reduce(Agent{}, SessionObservation{Key: key, Evidence: all})

		shuffled := append([]Evidence(nil), all...)
		for _, i := range rng.Perm(len(all))[:rng.IntN(len(all)+1)] {
			shuffled = append(shuffled, all[i])
		}
		rng.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		require.Equal(t, want, Reduce(Agent{}, SessionObservation{Key: key, Evidence: shuffled}), "evidence %+v", all)
	}
}

// "Input given" on a hook's wait ends it: the hook's record stays after the
// request was answered. A state file's own wait is not ended this way.
func TestReduce_AnAnsweredHookWaitNoLongerWaits(t *testing.T) {
	permission := Evidence{
		Source: SourceHook, Reading: ReadingWaiting, Observed: 10, Since: 7,
		WaitingFor: "a permission", WaitStart: 7, WaitKind: "permission",
	}
	question := Evidence{
		Source: SourceStateFile, Reading: ReadingWaiting, Observed: 10, Since: 5,
		WaitingFor: "a question", WaitStart: 4, WaitKind: "ask",
	}
	answered := map[string]bool{WaitSignature(key, 7, "permission"): true, WaitSignature(key, 4, "ask"): true}

	busy := file(ReadingBusy, 3)
	got := Reduce(Agent{}, SessionObservation{
		Key: key, Answered: answered, Evidence: []Evidence{running(), busy, permission},
	})
	assert.Equal(t, StateBusy, got.State)
	assert.Equal(t, int64(3), got.Since)
	assert.Empty(t, got.WaitID)

	newer := permission
	newer.WaitStart, newer.Since = 9, 9
	got = Reduce(Agent{}, SessionObservation{Key: key, Answered: answered, Evidence: []Evidence{running(), busy, newer}})
	assert.Equal(t, StateWait, got.State, "a later request of the turn waits again")

	got = Reduce(Agent{}, SessionObservation{Key: key, Answered: answered, Evidence: []Evidence{running(), question}})
	assert.Equal(t, StateWait, got.State, "a state file's wait ends when the vendor writes its next status")
}

// Folding an observation that carries no evidence leaves the earlier agent's
// evidence in place: change notifications are deltas, not a fresh collection.
func TestReduce_FoldingKeepsEvidenceTheNextObservationDoesNotRepeat(t *testing.T) {
	permission := Evidence{
		Source: SourceHook, Reading: ReadingWaiting, Observed: 10, Since: 7,
		WaitingFor: "a permission", WaitStart: 7, WaitKind: "permission",
	}
	prev := Reduce(Agent{}, SessionObservation{
		Key: key, Evidence: []Evidence{running(), file(ReadingBusy, 3), permission},
	})

	got := Reduce(prev, SessionObservation{Key: key})
	require.Equal(t, prev, got)
}

// A state file whose state began after a hook belongs to what the session
// did after that hook. The older hook is retracted rather than reviving its
// wait in a later busy turn. One that began at the hook's own time may be a
// hook of that turn, so it is kept even when the file is read again later.
func TestReduce_ANewerStateFileRetractsAnOlderHook(t *testing.T) {
	permission := Evidence{
		Source: SourceHook, Reading: ReadingWaiting, Observed: 15, Since: 7,
		WaitingFor: "a permission", WaitStart: 7, WaitKind: "permission",
	}
	first := file(ReadingBusy, 3)
	prev := Reduce(Agent{}, SessionObservation{Key: key, Evidence: []Evidence{running(), first, permission}})
	require.Equal(t, StateWait, prev.State)

	next := file(ReadingBusy, 11)
	next.Observed = 20
	got := Reduce(prev, SessionObservation{Key: key, Evidence: []Evidence{next}})
	assert.Equal(t, StateBusy, got.State)
	assert.Equal(t, int64(11), got.Since)
	assert.NotContains(t, got.Evidence, permission)

	oneShot := Reduce(Agent{}, SessionObservation{Key: key, Evidence: []Evidence{running(), first, permission, next}})
	assert.Equal(t, got, oneShot, "retraction is a rule of the evidence, not of how it was grouped")

	sameTime := file(ReadingBusy, permission.Since)
	sameTime.Observed = permission.Observed + 10
	got = Reduce(prev, SessionObservation{Key: key, Evidence: []Evidence{sameTime}})
	assert.Equal(t, StateWait, got.State, "state-file evidence as old as the hook does not retract it")
}

// A zero causal time cannot prove a hook stale. In particular a newer read
// of the state file does not retract it while either side's time is unknown.
func TestReduce_UntimedEvidenceDoesNotRetractAHook(t *testing.T) {
	for name, times := range map[string][2]int64{
		"state file time unknown": {0, 7},
		"hook time unknown":       {8, 0},
	} {
		t.Run(name, func(t *testing.T) {
			permission := Evidence{
				Source: SourceHook, Reading: ReadingWaiting, Observed: 10, Since: times[1],
				WaitingFor: "a permission", WaitStart: times[1], WaitKind: "permission",
			}
			busy := file(ReadingBusy, times[0])
			busy.Observed = 20
			got := Reduce(Agent{}, SessionObservation{Key: key, Evidence: []Evidence{running(), busy, permission}})
			assert.Equal(t, StateWait, got.State)
		})
	}
}

// Reading the same state file again does not make its turn newer. The hook
// that belongs to that turn stays live.
func TestReduce_RereadingTheSameStateFileDoesNotRetractALiveHook(t *testing.T) {
	busy := file(ReadingBusy, 100)
	busy.Observed = 100
	permission := Evidence{
		Source: SourceHook, Reading: ReadingWaiting, Observed: 110, Since: 105,
		WaitingFor: "a permission", WaitStart: 105, WaitKind: "permission",
	}
	prev := Reduce(Agent{}, SessionObservation{Key: key, Evidence: []Evidence{running(), busy, permission}})
	require.Equal(t, StateWait, prev.State)

	reread := busy
	reread.Observed = 120
	got := Reduce(prev, SessionObservation{Key: key, Evidence: []Evidence{reread}})
	assert.Equal(t, StateWait, got.State)
	assert.Contains(t, got.Evidence, permission)
}

// A hook read after the next turn's state file still belongs to the earlier
// turn when its own record says so. Reading it later does not revive it.
func TestReduce_AStateFileOfALaterTurnRetractsAHookReadAfterIt(t *testing.T) {
	next := file(ReadingBusy, 180)
	next.Observed = 200
	prev := Reduce(Agent{}, SessionObservation{Key: key, Evidence: []Evidence{running(), next}})
	require.Equal(t, StateBusy, prev.State)

	stale := Evidence{
		Source: SourceHook, Reading: ReadingWaiting, Observed: 210, Since: 105,
		WaitingFor: "a permission", WaitStart: 105, WaitKind: "permission",
	}
	got := Reduce(prev, SessionObservation{Key: key, Evidence: []Evidence{stale}})
	assert.Equal(t, StateBusy, got.State)
	assert.NotContains(t, got.Evidence, stale)
}

// A process observed running after it was observed exited is a later process
// fact (a resume, for example). It supersedes only the process evidence; the
// session's other evidence is left to the same newest-evidence rules, as a
// fresh collection would read it.
func TestReduce_ARunAfterAnExitSupersedesOnlyTheProcessEvidence(t *testing.T) {
	exited := Evidence{Source: SourceProcess, Reading: ReadingExited, Since: 9, Observed: 10}
	idle := file(ReadingIdle, 8)
	prev := Reduce(Agent{}, SessionObservation{Key: key, Evidence: []Evidence{exited, idle}})
	require.Equal(t, StateStop, prev.State)

	resumed := running()
	resumed.Since, resumed.Observed = 11, 20
	got := Reduce(prev, SessionObservation{Key: key, Evidence: []Evidence{resumed}})
	assert.Equal(t, StateIdle, got.State)
	assert.Equal(t, int64(8), got.Since)
}

// The process's own time orders a run after an exit. Observation in the same
// millisecond, or after a backward step of the host clock, does not keep the
// resumed session stopped.
func TestReduce_ARunAfterAnExitIsOrderedByItsProcessTime(t *testing.T) {
	for _, observed := range []int64{100, 99} {
		t.Run(fmt.Sprintf("observed %d", observed), func(t *testing.T) {
			exited := Evidence{Source: SourceProcess, Reading: ReadingExited, Since: 90, Observed: 100}
			idle := file(ReadingIdle, 8)
			prev := Reduce(Agent{}, SessionObservation{Key: key, Evidence: []Evidence{exited, idle}})
			require.Equal(t, StateStop, prev.State)

			resumed := running()
			resumed.Since, resumed.Observed = 100, observed
			got := Reduce(prev, SessionObservation{Key: key, Evidence: []Evidence{resumed}})
			assert.Equal(t, StateIdle, got.State)
		})
	}
}

// When a run and an exit carry the same process time, their order within
// that time is not known. Observation order decides; observed together, the
// exit keeps its existing conservative answer.
func TestReduce_ProcessEvidenceAtTheSameTimeIsOrderedByObservation(t *testing.T) {
	exited := Evidence{Source: SourceProcess, Reading: ReadingExited, Since: 90, Observed: 100}
	idle := file(ReadingIdle, 8)
	newPrev := func() Agent {
		prev := Reduce(Agent{}, SessionObservation{Key: key, Evidence: []Evidence{exited, idle}})
		require.Equal(t, StateStop, prev.State)
		return prev
	}

	resumed := running()
	resumed.Since, resumed.Observed = 90, 101
	got := Reduce(newPrev(), SessionObservation{Key: key, Evidence: []Evidence{resumed}})
	assert.Equal(t, StateIdle, got.State)

	resumed.Observed = exited.Observed
	got = Reduce(newPrev(), SessionObservation{Key: key, Evidence: []Evidence{resumed}})
	assert.Equal(t, StateStop, got.State)
}

// Hook retraction depends on the times inside the evidence, not on which
// file was read last or how the reads were grouped. A hook at the turn's
// start still belongs to that turn; only an earlier hook is stale.
func TestReduce_HookRetractionDependsOnEvidenceTimesNotGrouping(t *testing.T) {
	rng := rand.New(rand.NewPCG(5, 6)) //nolint:gosec // a fixed seed makes the property test repeatable
	for range 2000 {
		turnStart := 20 + rng.Int64N(100)
		hookAt := turnStart + rng.Int64N(5) - 2
		busy := Evidence{
			Source: SourceStateFile, Reading: ReadingBusy, Since: turnStart, Observed: rng.Int64N(400),
		}
		permission := Evidence{
			Source: SourceHook, Reading: ReadingWaiting, Since: hookAt, Observed: rng.Int64N(400),
			WaitingFor: "a permission", WaitStart: hookAt, WaitKind: "permission",
		}
		all := []Evidence{running(), busy, permission}
		wantState := StateWait
		if hookAt < turnStart {
			wantState = StateBusy
		}
		want := Reduce(Agent{}, SessionObservation{Key: key, Evidence: all})
		require.Equal(t, wantState, want.State, "turn start %d, hook %d", turnStart, hookAt)

		chunks := make([][]Evidence, 1+rng.IntN(3))
		for _, e := range all {
			i := rng.IntN(len(chunks))
			chunks[i] = append(chunks[i], e)
		}
		rng.Shuffle(len(chunks), func(i, j int) { chunks[i], chunks[j] = chunks[j], chunks[i] })

		got := Agent{}
		for _, chunk := range chunks {
			got = Reduce(got, SessionObservation{Key: key, Evidence: chunk})
		}
		require.Equal(t, want, got, "turn start %d, hook %d, evidence %+v", turnStart, hookAt, all)
	}
}

// Folding change notifications in any contiguous grouping decides the same
// agent as reducing all of their evidence in one observation. The generated
// stream is causally coherent, as a change observer emits it: observation
// order is strict, and one source's own causal time never goes backwards in
// that order.
func TestReduce_FoldingObservationsDecidesTheSameAgentAsOneObservation(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4)) //nolint:gosec // a fixed seed makes the property test repeatable
	readings := []Reading{
		ReadingBusy, ReadingWaiting, ReadingIdle, ReadingNoSession, ReadingUnrecognized, ReadingRunning, ReadingExited,
	}
	answered := map[string]bool{WaitSignature(key, 1, "a"): true}
	for range 2000 {
		all := make([]Evidence, rng.IntN(9))
		lastSince := map[Source]int64{}
		for i := range all {
			source := Source(1 + rng.IntN(3))
			since := lastSince[source] + rng.Int64N(3)
			lastSince[source] = since
			all[i] = Evidence{
				Source:     source,
				Reading:    readings[rng.IntN(len(readings))],
				Observed:   int64(i + 1),
				Since:      since,
				WaitStart:  rng.Int64N(3),
				WaitKind:   []string{"", "a", "b"}[rng.IntN(3)],
				WaitingFor: []string{"", "x"}[rng.IntN(2)],
			}
		}
		want := Reduce(Agent{}, SessionObservation{Key: key, Answered: answered, Evidence: all})

		chunks := [][]Evidence{{}}
		for _, e := range all {
			if len(chunks) < 4 && rng.IntN(2) == 0 {
				chunks = append(chunks, nil)
			}
			chunks[len(chunks)-1] = append(chunks[len(chunks)-1], e)
		}

		got := Agent{}
		for _, chunk := range chunks {
			got = Reduce(got, SessionObservation{Key: key, Answered: answered, Evidence: chunk})
		}
		require.Equal(t, want, got, "evidence %+v", all)
	}
}
