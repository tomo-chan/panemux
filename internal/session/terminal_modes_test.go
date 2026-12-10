package session

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReplayBuffer_EvictedModesFoldTheFinalStateOfDroppedModeChanges(t *testing.T) {
	filler := strings.Repeat("x", 64)
	for _, tc := range []struct {
		name   string
		want   string
		chunks []string
	}{
		{name: "nothing evicted", chunks: []string{"\x1b[?1000h"}, want: ""},
		{name: "set then evicted", chunks: []string{"\x1b[?1049h\x1b[?1000h", filler}, want: "\x1b[?1049h\x1b[?1000h"},
		{name: "last change wins in first-seen order", chunks: []string{"\x1b[?1000h\x1b[?1006h\x1b[?1000l", filler},
			want: "\x1b[?1000l\x1b[?1006h"},
		{name: "several parameters", chunks: []string{"\x1b[?1002;1006h", filler}, want: "\x1b[?1002h\x1b[?1006h"},
		{name: "split across chunks", chunks: []string{"\x1b[?10", "49h", filler}, want: "\x1b[?1049h"},
		{name: "keypad mode", chunks: []string{"\x1b=\x1b[?1h", filler}, want: "\x1b[?1h\x1b="},
		{name: "keypad reset", chunks: []string{"\x1b=\x1b>", filler}, want: "\x1b>"},
		{name: "public modes and other CSI are ignored", chunks: []string{"\x1b[4h\x1b[2J\x1b[1;31m", filler}, want: ""},
		{name: "cancel abandons a sequence", chunks: []string{"\x1b[?1000\x18h", filler}, want: ""},
		{name: "ESC restarts inside CSI", chunks: []string{"\x1b[?10\x1b[?2004h", filler}, want: "\x1b[?2004h"},
		{name: "intermediate byte voids a private sequence", chunks: []string{"\x1b[?1$h\x1b[5$p", filler}, want: ""},
		{name: "oversized parameter is ignored", chunks: []string{"\x1b[?99999999h", filler}, want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newReplayBuffer(64)
			for _, chunk := range tc.chunks {
				r.append([]byte(chunk))
			}
			require.Equal(t, tc.want, string(r.evictedModes()))
		})
	}
}

func TestReplayBuffer_EvictedModesAreBoundedAndReset(t *testing.T) {
	r := newReplayBuffer(8)
	var modes strings.Builder
	for i := range terminalModesMax + 10 {
		fmt.Fprintf(&modes, "\x1b[?%dh", 100+i)
	}
	r.append([]byte(modes.String()))
	r.append([]byte("12345678"))
	require.Equal(t, terminalModesMax, strings.Count(string(r.evictedModes()), "h"))
	r.reset()
	require.Empty(t, r.evictedModes())
}
