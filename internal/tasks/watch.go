package tasks

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// gateMaxAge is the longest the live collection goes without running, for
// inputs the gate cannot see (a tmux layout change, an agent process
// changing directory).
const gateMaxAge = 30 * time.Second

// watchedProc is one process of the user's, as the process table names it:
// a PID is reused, a PID and its start time are not.
type watchedProc struct {
	pid   int
	start int64
}

// changeGate decides whether the local live collection must run its script
// again, or whether its last output still describes the host. The output is
// a function of the agents' processes and the files they write, so the gate
// compares those: the agent processes (classified once per process by the
// same prefilter the script uses), and the files and directories the
// collect adapters name. Reading them costs a process-table read and a few
// stat calls, without starting any program; the script it saves starts
// dozens (issue #595). See docs/backend/tasks/collection.md.
type changeGate struct {
	now      func() time.Time
	relevant *regexp.Regexp
	procs    func() ([]watchedProc, error)
	args     func(watchedProc) (string, error)
	known    map[watchedProc]bool
	lastAt   time.Time
	home     string
	last     string
	paths    []string
	maxAge   time.Duration
}

// newLocalGate is the gate of this machine's own collection.
func newLocalGate(home string, now func() time.Time) *changeGate {
	return &changeGate{
		home:     home,
		paths:    collectPlan.watch,
		relevant: regexp.MustCompile(collectPlan.prefilter),
		procs:    listProcs,
		args:     procArgs,
		now:      now,
		maxAge:   gateMaxAge,
	}
}

// changed reports whether the collection must run, and if so takes the
// current inputs as the ones it ran on. It runs whenever it cannot look.
func (g *changeGate) changed() bool {
	now := g.now()
	sig, err := g.signature()
	if err != nil || sig != g.last || now.Sub(g.lastAt) >= g.maxAge {
		g.last = sig
		if err != nil {
			g.last = ""
		}
		g.lastAt = now
		return true
	}
	return false
}

func (g *changeGate) signature() (string, error) {
	procs, err := g.procs()
	if err != nil {
		return "", err
	}
	if g.known == nil {
		g.known = map[watchedProc]bool{}
	}
	seen := make(map[watchedProc]bool, len(procs))
	var parts []string
	for _, p := range procs {
		seen[p] = true
		agent, ok := g.known[p]
		if !ok {
			command, err := g.args(p)
			if err != nil {
				continue // gone, or not ours to read: asked again next time
			}
			agent = g.relevant.MatchString(firstTwoFields(command))
			g.known[p] = agent
		}
		if agent {
			parts = append(parts, fmt.Sprintf("p %d %d", p.pid, p.start))
		}
	}
	for p := range g.known {
		if !seen[p] {
			delete(g.known, p)
		}
	}
	day := g.now()
	const layout = "2006/01/02"
	dates := strings.NewReplacer("{today}", day.Format(layout), "{yesterday}", day.AddDate(0, 0, -1).Format(layout))
	for _, rel := range g.paths {
		parts = append(parts, statLines(filepath.Join(g.home, dates.Replace(rel)))...)
	}
	sort.Strings(parts)
	return strings.Join(parts, "\n"), nil
}

// firstTwoFields is what the script's prefilter matches: the program and its
// first argument, in lower case.
func firstTwoFields(command string) string {
	fields := strings.Fields(command)
	//mutation:exempt[CONDITIONALS_BOUNDARY] equivalent — with exactly two fields, fields[:2] is fields
	if len(fields) > 2 {
		fields = fields[:2]
	}
	return strings.ToLower(strings.Join(fields, " "))
}

// statLines describes path: its modification time and size, and for a
// directory each entry's too. A missing path is a line of its own, so it
// appearing is a change.
func statLines(path string) []string {
	info, err := os.Stat(path)
	if err != nil {
		return []string{"- " + path}
	}
	lines := []string{fmt.Sprintf("f %s %d %d", path, info.ModTime().UnixNano(), info.Size())}
	if !info.IsDir() {
		return lines
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return lines
	}
	for _, e := range entries {
		if fi, err := e.Info(); err == nil {
			lines = append(lines, fmt.Sprintf("f %s %d %d", filepath.Join(path, e.Name()), fi.ModTime().UnixNano(), fi.Size()))
		}
	}
	return lines
}

// parseProcArgs2 reads a kern.procargs2 buffer: argc, the executable path
// and its padding, then argc arguments, each NUL-terminated.
func parseProcArgs2(buf []byte) string {
	//mutation:exempt[CONDITIONALS_BOUNDARY] equivalent — a 4-byte buffer has no path either way and gives ""
	if len(buf) < 4 {
		return ""
	}
	argc := int(binary.LittleEndian.Uint32(buf[:4]))
	rest := buf[4:]
	end := strings.IndexByte(string(rest), 0)
	if end < 0 {
		return ""
	}
	rest = rest[end:]
	for len(rest) > 0 && rest[0] == 0 {
		rest = rest[1:]
	}
	args := strings.SplitN(string(rest), "\x00", argc+1)
	//mutation:exempt[CONDITIONALS_BOUNDARY] equivalent — with argc entries, args[:argc] is args
	if len(args) > argc {
		args = args[:argc]
	}
	return strings.Join(args, " ")
}
