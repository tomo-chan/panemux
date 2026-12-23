package session

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"unicode"
)

var openHomeFilePathsForPIDFn = openHomeFilePathsForPID

// openHomeFilePathsForPID reads open-file evidence without newline framing.
// Linux's /proc entries are already separate symlinks; macOS uses lsof's
// NUL-terminated machine-readable fields so a newline in a name cannot invent
// another record.
func openHomeFilePathsForPID(pid int) ([]string, error) {
	switch runtime.GOOS {
	case goosLinux:
		return openFilePathsForPID(pid)
	case goosDarwin:
		pidArg, err := processIDArg(pid)
		if err != nil {
			return nil, err
		}
		out, err := exec.Command("lsof", "-a", "-p", pidArg, "-F", "n0").Output()
		if err != nil {
			return nil, fmt.Errorf("lsof framed files: %w", err)
		}
		_, paths := parseFramedOpenFileEvidence(out)
		return paths, nil
	default:
		return nil, fmt.Errorf("open file inspection not supported on %s", runtime.GOOS)
	}
}

var openHomeFrameMarkerFn = newOpenHomeFrameMarker

// newOpenHomeFrameMarker changes every probe, so shell startup output cannot
// accidentally or predictably reproduce the synchronization line. crypto/rand
// crashes rather than returning an error on supported Go versions, so there is
// no error to handle here.
func newOpenHomeFrameMarker() string {
	var random [8]byte
	_, _ = rand.Read(random[:])
	return "__panemux-openhome-" + hex.EncodeToString(random[:]) + "__"
}

// framedOpenFileEvidencePayload discards everything before the probe's
// randomized marker line. The command emits a leading newline before the
// marker, so even startup output without a trailing newline cannot merge into
// it. The first occurrence is the probe's synchronization point; paths and
// startup text are data after or before it, never a reason to rescan later.
func framedOpenFileEvidencePayload(data []byte, marker string) ([]byte, bool) {
	if marker == "" {
		return nil, false
	}
	delim := []byte("\n" + marker + "\n")
	idx := bytes.Index(data, delim)
	if idx < 0 {
		return nil, false
	}
	return data[idx+len(delim):], true
}

// parseFramedOpenFileEvidence parses the NUL-terminated field stream the
// fixed remote probe and lsof -F n0 produce. Uppercase N fields are raw /proc
// symlink targets; lowercase n fields are lsof's printable-escaped names.
// lsof separates file sets with an extra newline outside the NUL-terminated
// fields; that newline is framing, not part of the next field.
func parseFramedOpenFileEvidence(data []byte) (home string, paths []string) {
	for _, field := range bytes.Split(data, []byte{0}) {
		field = bytes.TrimLeft(field, "\n")
		if len(field) < 2 {
			continue
		}
		switch field[0] {
		case 'h':
			home = string(field[1:])
		case 'N':
			paths = append(paths, string(field[1:]))
		case 'n':
			if path, ok := unescapeLsofPath(string(field[1:])); ok {
				paths = append(paths, path)
			}
		}
	}
	return home, paths
}

// unescapeLsofPath reverses the printable escaping lsof documents for its
// output: doubled backslashes, the C forms \b \f \r \n and \t, control bytes
// in caret form, and hexadecimal bytes in \xhh form. Escapes are decoded in
// one pass, so a literal backslash before "x41" cannot become hex after its
// own decoding. A shape outside that grammar is not a path lsof could have
// meant unambiguously, so the caller drops it.
func unescapeLsofPath(path string) (string, bool) {
	var decoded strings.Builder
	decoded.Grow(len(path))
	for len(path) > 0 {
		var escape byte
		var rest string
		ok := true
		switch path[0] {
		case '\\':
			escape, rest, ok = lsofBackslashEscape(path[1:])
		case '^':
			escape, rest = lsofCaretEscape(path)
		default:
			escape, rest = path[0], path[1:]
		}
		if !ok {
			return "", false
		}
		decoded.WriteByte(escape)
		path = rest
	}
	return decoded.String(), true
}

func lsofBackslashEscape(rest string) (escape byte, remainder string, ok bool) {
	if len(rest) == 0 {
		return 0, "", false
	}
	switch rest[0] {
	case '\\':
		return '\\', rest[1:], true
	case 'b':
		return '\b', rest[1:], true
	case 'f':
		return '\f', rest[1:], true
	case 'r':
		return '\r', rest[1:], true
	case 'n':
		return '\n', rest[1:], true
	case 't':
		return '\t', rest[1:], true
	case 'x':
		if len(rest) < 3 {
			return 0, "", false
		}
		hi, hiOK := lsofHexValue(rest[1])
		lo, loOK := lsofHexValue(rest[2])
		if !hiOK || !loOK {
			return 0, "", false
		}
		return hi<<4 | lo, rest[3:], true
	default:
		return 0, "", false
	}
}

func lsofCaretEscape(path string) (escape byte, remainder string) {
	if len(path) >= 2 && path[1] >= '@' && path[1] <= '_' {
		return path[1] - '@', path[2:]
	}
	return path[0], path[1:]
}

func lsofHexValue(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	default:
		return 0, false
	}
}

func validateOpenHomeRoot(homeRoot string) error {
	if !validHomeRootPath.MatchString(homeRoot) || strings.Contains(homeRoot, "..") {
		return fmt.Errorf("unsafe home-relative open-file root %q", homeRoot)
	}
	return nil
}

func openHomeRelativePaths(home, homeRoot string, paths []string) []string {
	home = strings.TrimRight(home, "/")
	if home == "" {
		return nil
	}
	prefix := home + "/" + strings.Trim(homeRoot, "/") + "/"
	var relatives []string
	for _, path := range paths {
		if strings.ContainsFunc(path, unicode.IsControl) || !strings.HasPrefix(path, prefix) {
			continue
		}
		relative := strings.TrimPrefix(path, prefix)
		if relative == "" {
			continue
		}
		relatives = append(relatives, relative)
	}
	return relatives
}
