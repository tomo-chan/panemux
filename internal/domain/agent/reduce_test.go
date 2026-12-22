package agent

import (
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
			got := Reduce(SessionObservation{Key: key, Evidence: tt.evidence})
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
	got := Reduce(SessionObservation{Key: key, Evidence: []Evidence{running(), idle, stale}})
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
		got := Reduce(SessionObservation{Key: key, Evidence: evidence})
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
		want := Reduce(SessionObservation{Key: key, Evidence: all})

		shuffled := append([]Evidence(nil), all...)
		for _, i := range rng.Perm(len(all))[:rng.IntN(len(all)+1)] {
			shuffled = append(shuffled, all[i])
		}
		rng.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		require.Equal(t, want, Reduce(SessionObservation{Key: key, Evidence: shuffled}), "evidence %+v", all)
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
	got := Reduce(SessionObservation{Key: key, Answered: answered, Evidence: []Evidence{running(), busy, permission}})
	assert.Equal(t, StateBusy, got.State)
	assert.Equal(t, int64(3), got.Since)
	assert.Empty(t, got.WaitID)

	newer := permission
	newer.WaitStart, newer.Since = 9, 9
	got = Reduce(SessionObservation{Key: key, Answered: answered, Evidence: []Evidence{running(), busy, newer}})
	assert.Equal(t, StateWait, got.State, "a later request of the turn waits again")

	got = Reduce(SessionObservation{Key: key, Answered: answered, Evidence: []Evidence{running(), question}})
	assert.Equal(t, StateWait, got.State, "a state file's wait ends when the vendor writes its next status")
}
