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
			got := Reduce(Agent{}, Observation{Key: key, Evidence: tt.evidence})
			got.Evidence = nil
			want := *tt.want
			want.Key = key
			assert.Equal(t, want, got)
		})
	}
}

func TestReduce_LaterEvidenceOfASourceReplacesTheEarlier(t *testing.T) {
	busy := Reduce(Agent{}, Observation{Key: key, Evidence: []Evidence{running(), file(ReadingBusy, 3)}})
	idle := file(ReadingIdle, 8)
	idle.Observed = 20
	got := Reduce(busy, Observation{Key: key, Evidence: []Evidence{idle}})
	assert.Equal(t, StateIdle, got.State)
	assert.Equal(t, int64(8), got.Since)

	stale := file(ReadingBusy, 3)
	stale.Observed = 5
	assert.Equal(t, StateIdle, Reduce(got, Observation{Key: key, Evidence: []Evidence{stale}}).State,
		"evidence observed before the kept one does not replace it")
}

func TestReduce_DoesNotFoldAnotherSessionsEvidence(t *testing.T) {
	other := Reduce(Agent{}, Observation{Key: Key{Host: "h", Vendor: "codex", SessionID: "t"},
		Evidence: []Evidence{running(), file(ReadingBusy, 3)}})
	got := Reduce(other, Observation{Key: key})
	assert.Equal(t, StateUnknown, got.State)
	assert.Empty(t, got.Evidence)
}

// Evidence split into observations any way, in any order and with repeats,
// reduces to the same agent as all of it at once.
func TestReduce_OrderAndRepetitionDoNotMatter(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // a fixed seed makes the property test repeatable
	readings := []Reading{
		ReadingBusy, ReadingWaiting, ReadingIdle, ReadingNoSession, ReadingUnrecognized, ReadingRunning, ReadingExited,
	}
	random := func() Evidence {
		return Evidence{
			Source:     Source(rng.IntN(3)),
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
		want := Reduce(Agent{}, Observation{Key: key, Evidence: all})

		shuffled := append([]Evidence(nil), all...)
		for _, i := range rng.Perm(len(all)) {
			shuffled = append(shuffled, all[i])
		}
		rng.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		got := Reduce(Agent{}, Observation{Key: key})
		for len(shuffled) > 0 {
			n := 1 + rng.IntN(len(shuffled))
			got = Reduce(got, Observation{Key: key, Evidence: shuffled[:n]})
			shuffled = shuffled[n:]
		}
		require.Equal(t, want, got, "evidence %+v", all)
		require.Equal(t, want, Reduce(want, Observation{Key: key, Evidence: all}), "reducing again changes nothing")
	}
}
