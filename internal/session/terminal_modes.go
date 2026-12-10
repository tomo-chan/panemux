package session

import "strconv"

// terminalModesMax bounds how many distinct DEC private modes are remembered.
const terminalModesMax = 64

const terminalModeParamMax = 99999

// terminalModes folds the DEC private modes (CSI ? Pm h/l) and keypad mode
// (ESC = / ESC >) that evicted output changed. A replay that has lost those
// bytes reapplies their final state, so the browser keeps the alternate
// screen, mouse tracking, cursor-key mode and bracketed paste. It is a byte
// lexer for these sequences only, never a VT emulator.
type terminalModes struct {
	order  []int
	set    map[int]bool
	params []int
	param  int
	state  byte // ground, ESC, CSI start, private CSI, other CSI
	keypad byte // 0 when unchanged, otherwise '=' or '>'
}

const (
	modesGround byte = iota
	modesEscape
	modesCSIStart
	modesPrivate
	modesOtherCSI
)

func (t *terminalModes) consume(c byte) {
	if c == 0x18 || c == 0x1a {
		t.state = modesGround
		return
	}
	if c == 0x1b {
		t.state = modesEscape
		return
	}
	switch t.state {
	case modesEscape:
		t.state = modesGround
		switch c {
		case '[':
			t.state = modesCSIStart
		case '=', '>':
			t.keypad = c
		}
	case modesCSIStart:
		t.params, t.param = t.params[:0], 0
		switch {
		case c == '?':
			t.state = modesPrivate
		case isCSIFinal(c):
			t.state = modesGround
		default:
			t.state = modesOtherCSI
		}
	case modesPrivate:
		t.consumePrivate(c)
	case modesOtherCSI:
		if isCSIFinal(c) {
			t.state = modesGround
		}
	}
}

func (t *terminalModes) consumePrivate(c byte) {
	switch {
	case c >= '0' && c <= '9':
		if t.param <= terminalModeParamMax {
			t.param = t.param*10 + int(c-'0')
		}
	case c == ';':
		t.params = append(t.params, t.param)
		t.param = 0
	case c == 'h' || c == 'l':
		t.state = modesGround
		for _, mode := range append(t.params, t.param) {
			t.record(mode, c == 'h')
		}
	case isCSIFinal(c):
		t.state = modesGround
	default:
		t.state = modesOtherCSI
	}
}

func isCSIFinal(c byte) bool { return c >= 0x40 && c <= 0x7e }

func (t *terminalModes) record(mode int, on bool) {
	if mode > terminalModeParamMax {
		return
	}
	if _, seen := t.set[mode]; !seen {
		if len(t.order) == terminalModesMax {
			return
		}
		if t.set == nil {
			t.set = make(map[int]bool)
		}
		t.order = append(t.order, mode)
	}
	t.set[mode] = on
}

// sequence returns the escape sequences that reapply the folded modes.
func (t *terminalModes) sequence() []byte {
	var out []byte
	for _, mode := range t.order {
		out = append(out, "\x1b[?"...)
		out = strconv.AppendInt(out, int64(mode), 10)
		if t.set[mode] {
			out = append(out, 'h')
		} else {
			out = append(out, 'l')
		}
	}
	if t.keypad != 0 {
		out = append(out, 0x1b, t.keypad)
	}
	return out
}
