package agent

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestClaimLabels(t *testing.T) {
	target := Placement{Key: Key{Host: "h", Vendor: "codex"}, TmuxSession: "task-a"}
	at := func(vendor, session, tmux string) Placement {
		return Placement{Key: Key{Host: "h", Vendor: vendor, SessionID: session}, TmuxSession: tmux}
	}
	s1, s2, noID := at("codex", "s1", "task-a"), at("codex", "s2", "task-a"), at("codex", "", "task-a")
	grace := PendingLabelsGrace
	cases := []struct {
		name     string
		ids      []string
		sessions []Placement
		want     Claim
		age      time.Duration
	}{
		{"nothing there yet", nil, nil, ClaimWait, 0},
		{"nothing there past the grace", nil, nil, ClaimExpired, grace},
		{"just inside the grace", nil, nil, ClaimWait, grace - time.Nanosecond},
		{"one session", []string{"s1"}, []Placement{s1}, ClaimRecord, 0},
		{"one session listed twice", []string{"s1"}, []Placement{s1, s1}, ClaimRecord, 0},
		{"a session without an ID keeps them waiting beside one with an ID", []string{"s1"},
			[]Placement{s1, noID}, ClaimWait, grace},
		{"two sessions are ambiguous", []string{"s1", "s2"}, []Placement{s1, s2, noID}, ClaimAmbiguous, 0},
		{"another vendor neither claims nor holds them", nil,
			[]Placement{at("claude", "s1", "task-a"), at("claude", "", "task-a")}, ClaimExpired, grace},
		{"another tmux session is not theirs", nil, []Placement{at("codex", "s1", "task-b")}, ClaimWait, 0},
		{"outside tmux is not theirs", nil, []Placement{at("codex", "s1", "")}, ClaimWait, 0},
		{"another host is not theirs", nil,
			[]Placement{{Key: Key{Host: "g", Vendor: "codex", SessionID: "s1"}, TmuxSession: "task-a"}}, ClaimWait, 0},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			claim, ids := ClaimLabels(target, tt.age, tt.sessions)
			assert.Equal(t, tt.want, claim)
			assert.Equal(t, tt.ids, ids)
		})
	}
}
