package agmsg

import (
	"panemux/internal/board"
	"testing"

	"github.com/stretchr/testify/assert"
)

// These tests pin the one property agmsg's own driver-interface spec states
// about a message id: it is OPAQUE. api.sh's `messages` verb documents the
// id as TEXT and orders rows by each source's native counter (`events.seq` /
// `messages.id`), a value it explicitly never compares across sources — so
// the returned order is the only ordering signal a consumer may rely on.
//
// panemux originally compared ids numerically. That was correct only for
// agmsg's legacy integer rowids; the event-log driver emits UUIDv7, which
// parses as no integer at all, so every cursor comparison silently answered
// "nothing parses, everything is new" and the relay re-delivered its whole
// poll window forever. The Tier 2 contract tests catch that against a real
// install; these are its hermetic Tier 1 counterpart.

func rowsWithIDs(ids ...string) []board.Row {
	rows := make([]board.Row, 0, len(ids))
	for _, id := range ids {
		rows = append(rows, board.Row{ID: id, Host: "local"})
	}
	return rows
}

func idsOf(rows []board.Row) []string {
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	return ids
}

// Real UUIDv7 ids captured from agmsg 1.2.0. All four were written in the
// same millisecond, so they share the `01a02760-c340` prefix and differ only
// in random bits: sorting them as strings gives a DIFFERENT order than the
// one api.sh returned. Any comparison-based cursor is therefore wrong, not
// merely fragile.
var uuidIDs = []string{
	"01a02760-c340-7ec7-8f18-071cce739579",
	"01a02760-c340-7ae0-81eb-31430e02886a",
	"01a02760-c340-711a-8382-1825710d6878",
	"01a02760-c340-72ff-839b-0498652568bb",
}

type filterRowsAfterCase struct {
	name    string
	afterID string
	rows    []board.Row
	want    []string
}

func filterRowsAfterCases() []filterRowsAfterCase {
	uuidRows := rowsWithIDs(uuidIDs...)

	return []filterRowsAfterCase{
		{
			name:    "empty cursor means every row is new",
			rows:    uuidRows,
			afterID: "",
			want:    uuidIDs,
		},
		{
			// The regression: this cursor is lexicographically the LARGEST
			// of the four, so a string comparison would report nothing new,
			// while api.sh returned two rows after it.
			name:    "cursor anchors on position, not on how the id sorts",
			rows:    uuidRows,
			afterID: uuidIDs[1],
			want:    uuidIDs[2:],
		},
		{
			name:    "cursor on the newest row means nothing new",
			rows:    uuidRows,
			afterID: uuidIDs[3],
			want:    nil,
		},
		{
			// The cursor is absent from this response window (more than --limit
			// new rows, or the store was reset). Since keeps its compatibility
			// contract and re-delivers the window rather than silently skipping it.
			// The relay does not use that recovery policy: it paginates backward
			// with MessagesBefore and reports an absent cursor as possible loss.
			name:    "cursor absent from the response re-delivers the compatibility window",
			rows:    uuidRows,
			afterID: unknownCursorID,
			want:    uuidIDs,
		},
		{
			name:    "empty row set is well defined",
			rows:    nil,
			afterID: uuidIDs[3],
			want:    nil,
		},
		{
			// agmsg's legacy sqlite driver exposes integer rowids as decimal
			// strings. Positional anchoring keeps working for them, including
			// the case a string comparison gets wrong ("9" > "10").
			name:    "legacy integer ids still work",
			rows:    rowsWithIDs("1", "2", "3", "4"),
			afterID: "2",
			want:    []string{"3", "4"},
		},
		{
			name:    "legacy integer ids past the single-digit boundary",
			rows:    rowsWithIDs("8", "9", "10", "11"),
			afterID: "9",
			want:    []string{"10", "11"},
		},
		{
			// ids are host-scoped and agmsg promises no global uniqueness.
			// Anchoring on the LAST occurrence never re-delivers rows the
			// previous poll already handled.
			name:    "a repeated id anchors on its newest occurrence",
			rows:    rowsWithIDs("1", "2", "1", "3"),
			afterID: "1",
			want:    []string{"3"},
		},
	}
}

// unknownCursorID is a well-formed id that appears in no response — the
// shape a cursor takes once it is absent from the limited response window.
const unknownCursorID = "01a02760-0000-7000-8000-000000000000"

func TestFilterRowsAfter_OpaqueIDs(t *testing.T) {
	for _, tt := range filterRowsAfterCases() {
		t.Run(tt.name, func(t *testing.T) {
			got := filterRowsAfter(tt.rows, tt.afterID)
			if tt.want == nil {
				assert.Empty(t, got)
				return
			}
			assert.Equal(t, tt.want, idsOf(got))
		})
	}
}
