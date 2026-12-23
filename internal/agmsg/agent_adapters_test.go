package agmsg

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"panemux/internal/agent"
	"panemux/internal/ports"
)

// Every registration that declares board has exactly one transport type, and
// no other registration has one.
func TestBoardAdapters_MatchTheRegistry(t *testing.T) {
	registrations := agent.Registrations()
	require.NoError(t, ValidateBoardTypes(registrations))

	types, err := boardTypesByID(registrations)
	require.NoError(t, err)
	var ids []string
	for id := range types {
		ids = append(ids, id)
	}
	var want []string
	for _, registration := range registrations {
		if registration.Board != nil {
			want = append(want, registration.ID)
		}
	}
	assert.ElementsMatch(t, want, ids)
}

func TestValidateBoardTypesRefusesMissingInvalidAndDuplicateNames(t *testing.T) {
	valid := []ports.AgentRegistration{
		boardTypeRegistration("one", "one"),
		boardTypeRegistration("two", "two"),
		{ID: "task-only", Task: &ports.TaskProcessRule{}},
	}
	require.NoError(t, ValidateBoardTypes(valid), "a registration without board has no transport type")

	cases := []struct {
		name    string
		first   string
		second  string
		wantErr string
	}{
		{name: "missing", first: "", second: "two", wantErr: `board registration "one" has invalid agmsg type ""`},
		{
			name: "uppercase", first: "UPPER", second: "two",
			wantErr: `board registration "one" has invalid agmsg type "UPPER"`,
		},
		{
			name: "space", first: "bad name", second: "two",
			wantErr: `board registration "one" has invalid agmsg type "bad name"`,
		},
		{
			name:    "duplicate",
			first:   "same",
			second:  "same",
			wantErr: `board registration "two" duplicates agmsg type "same" used by "one"`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			registrations := []ports.AgentRegistration{
				boardTypeRegistration("one", tc.first),
				boardTypeRegistration("two", tc.second),
			}
			assert.EqualError(t, ValidateBoardTypes(registrations), tc.wantErr)
		})
	}
}

func boardTypeRegistration(id, agmsgType string) ports.AgentRegistration {
	return ports.AgentRegistration{
		ID:    id,
		Board: &ports.BoardProcessRule{AgmsgType: agmsgType},
	}
}
