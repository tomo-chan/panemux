package server

import (
	"context"
	"sort"
	"strings"
	"time"

	"panemux/internal/session"
)

// sessionWatchInterval is how often watchSessionStates looks.
const sessionWatchInterval = time.Second

// watchSessionStates calls touch whenever the panes' sessions or any of
// their states differ from the previous look, until ctx ends. A session
// reports its state only when asked, so this asks; it reads memory only and
// runs nothing on a host.
func watchSessionStates(ctx context.Context, m *session.Manager, every time.Duration, touch func()) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	last := sessionStates(m)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if now := sessionStates(m); now != last {
			last = now
			touch()
		}
	}
}

func sessionStates(m *session.Manager) string {
	var lines []string
	for _, s := range m.List() {
		lines = append(lines, s.ID()+"\x00"+string(s.State()))
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}
