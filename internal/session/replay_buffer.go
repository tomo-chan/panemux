package session

// replayBufferInitialBytes is the first allocation a pane's replay buffer makes.
// It matches pump()'s read size, so an ordinary pane's first chunk fits without
// a regrow, while a pane that produces almost nothing — a workspace can hold
// dozens — never pays for the whole window.
const replayBufferInitialBytes = 4096

// replayBuffer retains the newest `limit` bytes a session has produced.
//
// It is a ring: appending writes into storage the buffer already owns and moves
// two indices, so the steady-state cost is the length of the chunk rather than
// the length of the window. The slice it replaced re-sliced the whole window
// into a fresh allocation on every chunk, which `make bench` measured at ~598KB
// and two orders of magnitude of time per 4KB of pane output — issue #193.
//
// It is not safe for concurrent use; managedSession holds its mutex around
// every call.
type replayBuffer struct {
	buf   []byte
	modes terminalModes // DEC private and keypad modes changed by evicted bytes
	start int           // index of the oldest retained byte
	size  int           // number of retained bytes
	limit int           // most bytes ever retained; storage never grows past it
	head  replayBoundary
	// foldModes feeds evicted bytes to modes; only tmux histories set it.
	foldModes bool
}

func newReplayBuffer(limit int) *replayBuffer {
	return &replayBuffer{limit: limit}
}

// len reports how many bytes a snapshot would return.
func (r *replayBuffer) len() int { return r.size }

// capacity reports how much storage the buffer currently holds. It exists for
// the tests that pin both ends of the growth rule — never past the limit, and
// not the whole limit for a pane that has barely spoken.
func (r *replayBuffer) capacity() int { return len(r.buf) }

// reset drops everything retained, keeping the storage for reuse.
func (r *replayBuffer) reset() {
	r.start = 0
	r.size = 0
	r.head = replayBoundary{}
	r.modes = terminalModes{}
}

// evictedModes reapplies the terminal modes that evicted output changed.
func (r *replayBuffer) evictedModes() []byte { return r.modes.sequence() }

// append records chunk, dropping the oldest bytes once the limit is reached.
func (r *replayBuffer) append(chunk []byte) {
	if len(chunk) == 0 || r.limit == 0 {
		return
	}

	// Track only evicted bytes, not terminal screen state.
	evict := r.size + len(chunk) - r.limit
	for i := 0; i < evict; i++ {
		var c byte
		if i < r.size {
			c = r.buf[(r.start+i)%len(r.buf)]
		} else {
			c = chunk[i-r.size]
		}
		r.head.consume(c)
		if r.foldModes {
			r.modes.consume(c)
		}
	}

	// A chunk at least as large as the window makes everything already retained
	// unreachable, so there is nothing to preserve and no wrap to compute.
	//
	//mutation:exempt[CONDITIONALS_BOUNDARY] equivalent — at len(chunk) == limit the path below keeps chunk's own bytes too
	if len(chunk) >= r.limit {
		r.reserve(r.limit)
		copy(r.buf, chunk[len(chunk)-r.limit:])
		r.start = 0
		r.size = r.limit
		return
	}

	want := r.size + len(chunk)
	//mutation:exempt[CONDITIONALS_BOUNDARY] equivalent — at want == limit the clamp assigns the value want already has
	if want > r.limit {
		want = r.limit
	}
	r.reserve(want)

	// reserve guarantees len(r.buf) >= len(chunk), so at most one wrap occurs.
	end := (r.start + r.size) % len(r.buf)
	written := copy(r.buf[end:], chunk)
	copy(r.buf, chunk[written:])

	r.size += len(chunk)
	//mutation:exempt[CONDITIONALS_BOUNDARY] equivalent — at overflow == 0 both branches leave start and size alone
	if overflow := r.size - len(r.buf); overflow > 0 {
		r.start = (r.start + overflow) % len(r.buf)
		r.size = len(r.buf)
	}
}

// snapshot returns the retained bytes, oldest first, in a slice the caller owns.
// Subscribers keep it while the pane goes on producing output, so it must not
// alias the ring's storage.
//
// It appends into a nil slice rather than copying into a make()d one, because
// make zeroes the whole allocation before the copy overwrites it — a second
// pass over 256KB on the path a workspace switch pays per remounted pane. The
// two forms did not separate from container noise at -count 5, so this is
// chosen on the work it avoids, not on a measured gap.
func (r *replayBuffer) snapshot() []byte {
	if r.size == 0 {
		return nil
	}
	//mutation:exempt[CONDITIONALS_BOUNDARY] equivalent — at end == len(buf) the wrap path appends buf[:0], the same bytes
	if end := r.start + r.size; end <= len(r.buf) {
		return append([]byte(nil), r.buf[r.start:end]...)
	}
	out := append([]byte(nil), r.buf[r.start:]...)
	return append(out, r.buf[:r.start+r.size-len(r.buf)]...)
}

// reserve grows storage to hold at least n bytes, capped at the limit.
//
// Growth doubles, so a pane reaches the full window in a handful of copies and
// then never allocates again. It also linearizes: the retained bytes move to
// the front of the new storage, which is why append's wrap arithmetic only ever
// has to handle one wrap.
func (r *replayBuffer) reserve(n int) {
	if len(r.buf) >= n {
		return
	}

	grown := len(r.buf)
	//mutation:exempt[CONDITIONALS_BOUNDARY] equivalent — at grown == replayBufferInitialBytes the floor is a no-op
	if grown < replayBufferInitialBytes {
		grown = replayBufferInitialBytes
	}
	// Not equivalent: `<=` would double once more when n lands exactly on a
	// power of two, so storage would carry one step of slack it does not need.
	// Waived rather than tested because this loop decides only how much slack
	// the storage holds, never which bytes it retains — and the bound that
	// actually matters, that it stops at the limit, is asserted by
	// TestReplayBuffer_CapacityNeverExceedsLimit. A test that pinned the exact
	// doubling sequence would restate this loop rather than check anything.
	//mutation:exempt[CONDITIONALS_BOUNDARY] growth policy — an extra doubling changes slack, not retained bytes
	for grown < n {
		grown *= 2
	}
	//mutation:exempt[CONDITIONALS_BOUNDARY] equivalent — at grown == limit the cap assigns the value grown already has
	if grown > r.limit {
		grown = r.limit
	}

	next := make([]byte, grown)
	// The retained bytes are always contiguous here, so this needs none of the
	// two-part copy snapshot does. start moves only in append's eviction
	// branch, which sets size to the whole of storage at the same time — so a
	// wrapped ring is always a full one, and a full one never reaches this far,
	// because len(r.buf) >= n already returned above. If that ever stopped
	// holding, this slice expression would panic rather than quietly drop
	// output.
	copy(next, r.buf[r.start:r.start+r.size])
	r.buf = next
	r.start = 0
	// r.size is unchanged: growth only ever happens when everything retained
	// still fits, since a chunk large enough to evict it takes append's
	// oversized-chunk path instead.
}

// safeSnapshot trims only a leading fragment whose start has been evicted.
func (r *replayBuffer) safeSnapshot() []byte {
	out := r.snapshot()
	boundary := r.head
	for len(out) > 0 && (boundary.state != 0 || out[0]&0xc0 == 0x80) {
		boundary.consume(out[0])
		out = out[1:]
	}
	return out
}

// replayBoundary is a byte lexer at the eviction boundary, never a VT emulator.
type replayBoundary struct {
	state       byte // ground, ESC, CSI, OSC, control string, string ESC
	stringState byte
}

func (b *replayBoundary) consume(c byte) {
	if c == 0x18 || c == 0x1a {
		b.state = 0
		return
	}
	switch b.state {
	case 0:
		if c == 0x1b {
			b.state = 1
		}
	case 1:
		switch c {
		case '[':
			b.state = 2
		case ']':
			b.state = 3
		case 'P', 'X', '^', '_':
			b.state = 4
		default:
			if c >= 0x30 && c <= 0x7e {
				b.state = 0
			}
		}
	case 2:
		if c >= 0x40 && c <= 0x7e {
			b.state = 0
		} else if c == 0x1b {
			b.state = 1
		}
	case 3, 4:
		if c == 0x1b {
			b.stringState = b.state
			b.state = 5
		} else if c == 0x07 && b.state == 3 {
			b.state = 0
		}
	case 5:
		if c == '\\' {
			b.state = 0
		} else if c != 0x1b {
			b.state = b.stringState
		}
	}
}
