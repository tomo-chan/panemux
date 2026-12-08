package session

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

func TestReplayBuffer_SafeSnapshotTrimsEvictedSequences(t *testing.T) {
	for _, tc := range []struct {
		name, input, want string
		limit             int
	}{
		{"CSI", "\x1b[31mtext", "text", 8},
		{"OSC BEL", "\x1b]0;title\x07text", "text", 10},
		{"OSC ST", "\x1b]0;title\x1b\\text", "text", 10},
		{"DCS", "\x1bPpayload\x1b\\text", "text", 9},
		{"APC", "\x1b_payload\x1b\\text", "text", 9},
		{"escape intermediate", "\x1b(Btext", "text", 6},
		{"ESC lower final", "\x1b0text", "text", 5},
		{"ESC upper final", "\x1b~text", "text", 5},
		{"CSI lower final", "\x1b[@text", "text", 6},
		{"CSI upper final", "\x1b[~text", "text", 6},
		{"OSC UTF8 after escape", "\x1b]title\x1b日\\payload\x07text", "text", len("\x1b]title\x1b日\\payload\x07text") - 1},
		{"UTF8", "日本語text", "本語text", 11},
		{"complete", "\x1b[31mtext", "\x1b[31mtext", 32},
		{"unterminated", "\x1b]" + strings.Repeat("x", 20), "", 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newReplayBuffer(tc.limit)
			// Both one large append and pump-sized boundaries must retain parser state.
			r.append([]byte(tc.input))
			require.Equal(t, tc.want, string(r.safeSnapshot()))
			require.True(t, utf8.Valid(r.safeSnapshot()))
			r = newReplayBuffer(tc.limit)
			for _, b := range []byte(tc.input) {
				r.append([]byte{b})
			}
			require.Equal(t, tc.want, string(r.safeSnapshot()))
		})
	}
}
