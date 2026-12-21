package ports

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTaskRecordKey(t *testing.T) {
	rec := TaskRecord{Host: "gpu", Agent: "claude", SessionID: "s1", Done: true}
	assert.Equal(t, TaskRecordKey{Host: "gpu", Agent: "claude", SessionID: "s1"}, rec.Key())
}

func TestNormalizeTaskLabels(t *testing.T) {
	longest := strings.Repeat("あ", MaxTaskLabelLength)
	tooMany := make([]string, MaxTaskLabels+1)
	for i := range tooMany {
		tooMany[i] = "l" + strings.Repeat("x", i)
	}
	cases := []struct {
		name    string
		wantErr string
		in      []string
		want    []string
	}{
		{name: "nil", in: nil, want: nil},
		{name: "empty", in: []string{}, want: nil},
		{name: "kept in the order given", in: []string{"b", "a"}, want: []string{"b", "a"}},
		{name: "surrounding space trimmed", in: []string{"  payment "}, want: []string{"payment"}},
		{name: "duplicates dropped", in: []string{"a", "b", "a", " b"}, want: []string{"a", "b"}},
		{name: "case is significant", in: []string{"Docs", "docs"}, want: []string{"Docs", "docs"}},
		{name: "inner space and non-ASCII kept", in: []string{"sprint 42", "決済"}, want: []string{"sprint 42", "決済"}},
		{name: "longest allowed", in: []string{longest}, want: []string{longest}},
		{name: "blank", in: []string{"a", "   "}, wantErr: "label is empty"},
		{name: "too long", in: []string{strings.Repeat("x", MaxTaskLabelLength+1)}, wantErr: "longer than 32 characters"},
		{name: "control character", in: []string{"a\tb"}, wantErr: "control character"},
		{name: "newline", in: []string{"a\nb"}, wantErr: "control character"},
		{name: "control character first", in: []string{"\x01a"}, wantErr: "control character"},
		{name: "only a zero-width space", in: []string{"\u200b"}, wantErr: "format character"},
		{name: "zero-width space inside", in: []string{"a\u200bb"}, wantErr: "format character"},
		{name: "right-to-left override", in: []string{"a\u202ebc"}, wantErr: "format character"},
		{name: "line separator", in: []string{"a\u2028b"}, wantErr: "format character"},
		{name: "paragraph separator", in: []string{"a\u2029b"}, wantErr: "format character"},
		{name: "invalid UTF-8", in: []string{"a\xffb"}, wantErr: "not valid UTF-8"},
		{name: "most allowed", in: tooMany[:MaxTaskLabels], want: tooMany[:MaxTaskLabels]},
		{name: "too many", in: tooMany, wantErr: "more than 20 labels"},
		{name: "duplicates do not count toward the limit", in: append(append([]string{}, tooMany[:MaxTaskLabels]...), "l"),
			want: tooMany[:MaxTaskLabels]},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeTaskLabels(tc.in)
			if tc.wantErr != "" {
				require.ErrorIs(t, err, ErrInvalidTaskRecord)
				assert.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestValidAgentID(t *testing.T) {
	for _, id := range []string{"a", "agent", "agent-1", "a-b-c"} {
		assert.True(t, ValidAgentID(id), id)
	}
	for _, id := range []string{"", "A", "1agent", "agent--one", "-agent", "agent-", "agent_one", "agent/one"} {
		assert.False(t, ValidAgentID(id), id)
	}
}
