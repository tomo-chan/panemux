package hostlink

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"panemux/internal/hostexec"
	"panemux/internal/ports"
)

const maxFormatExample = 120

const (
	// probeTTL is how long a host's probe result is used before the next
	// full collection probes again.
	probeTTL = 5 * time.Minute
	// probeTimeout bounds one probe, apart from the collection's own time.
	probeTimeout = 5 * time.Second
	probeHeader  = "::panemux-probe v1"
	probeEnd     = "::end"
	probeFound   = "found"
	probeMissing = "missing"
)

// probeAgentIDs are the agents panemux can launch or resume: the CLIs the
// probe looks for. The registration order is the probe output order.
func probeAgentIDs(registrations []ports.AgentRegistration) []string {
	var ids []string
	for _, registration := range registrations {
		if registration.Launch != nil || registration.Resume != nil {
			ids = append(ids, registration.ID)
		}
	}
	return ids
}

func mustComposeProbe(ids []string) string {
	script, err := composeProbe(ids)
	//coverage:exempt runs only if a registry ID stops being a plain word, which registration validation forbids
	if err != nil {
		panic("hostlink: " + err.Error())
	}
	return script
}

const probePreamble = `LC_ALL=C
export LC_ALL
echo '` + probeHeader + `'
probe_cli() {
	bin=$(command -v "$1" 2>/dev/null)
	case $bin in
	/*) ;;
	*) bin=$("${SHELL:-/bin/sh}" -lc "command -v $1" </dev/null 2>/dev/null | tail -n 1) ;;
	esac
	case $bin in
	/*) if [ -f "$bin" ] && [ -x "$bin" ]; then echo "cli $1 ` + probeFound + `"; return; fi ;;
	esac
	echo "cli $1 ` + probeMissing + `"
}
`

func composeProbe(ids []string) (string, error) {
	var script strings.Builder
	script.WriteString(probePreamble)
	for _, id := range ids {
		// The ID is a word in "command -v $1" a login shell reads.
		if !validProcessHint.MatchString(id) {
			return "", fmt.Errorf("agent ID %q cannot be probed", id)
		}
		script.WriteString("probe_cli " + id + "\n")
	}
	script.WriteString("echo '" + probeEnd + "'\n")
	return script.String(), nil
}

// parseProbeOutput reads which CLIs the probe found. Text before the header
// (a profile's greeting) is skipped; anything else unexpected, or an agent
// not answered for, fails the probe.
func parseProbeOutput(out []byte, ids []string) (map[string]bool, error) {
	asked := map[string]bool{}
	for _, id := range ids {
		asked[id] = true
	}
	found := map[string]bool{}
	started, ended := false, false
	scanner := bufio.NewScanner(bytes.NewReader(out))
	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		switch {
		case !started:
			started = line == probeHeader
		case line == probeEnd:
			ended = true
		default:
			fields := strings.Fields(line)
			answered := len(fields) == 3 && (fields[2] == probeFound || fields[2] == probeMissing)
			if !answered || fields[0] != "cli" || !asked[fields[1]] {
				return nil, fmt.Errorf("agent probe printed %q", boundedText(line, maxFormatExample))
			}
			id := fields[1]
			if _, twice := found[id]; twice {
				return nil, fmt.Errorf("agent probe answered for %s twice", id)
			}
			found[id] = fields[2] == probeFound
		}
		if ended {
			break
		}
	}
	if !started || !ended {
		return nil, errors.New("agent probe output is incomplete")
	}
	for _, id := range ids {
		if _, ok := found[id]; !ok {
			return nil, fmt.Errorf("agent probe did not answer for %s", id)
		}
	}
	return found, nil
}

// probeEntry is a host's last probe: when it ran, what it found or why it
// failed, and the connection it used. The connection is nil for the panemux
// host.
type probeEntry struct {
	conn  hostexec.Conn
	at    time.Time
	found map[string]bool
	err   error
}

// freshFor reports whether a probe entry still suppresses another probe.
// Successful answers belong to the configured host for the whole TTL;
// failures belong only to the connection that produced them.
func (e probeEntry) freshFor(conn hostexec.Conn, now time.Time) bool {
	return now.Sub(e.at) < probeTTL && (e.err == nil || e.conn == conn)
}

// sameProbeResult is whether two probes found the same agents and failed the
// same way: only a different answer changes what the task list shows.
func sameProbeResult(a, b probeEntry) bool {
	return fmt.Sprint(a.err) == fmt.Sprint(b.err) && maps.Equal(a.found, b.found)
}

// boundedText is host-supplied text made safe to show and log: valid UTF-8,
// every control and invisible format character replaced, and at most limit
// runes, the last of them an ellipsis when it was cut.
func boundedText(s string, limit int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return utf8.RuneError
		}
		return r
	}, strings.ToValidUTF8(s, string(utf8.RuneError)))
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	return string([]rune(s)[:limit-1]) + "…"
}
