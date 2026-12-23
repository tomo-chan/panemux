package session

import (
	"bytes"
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

// parseFramedOpenFileEvidence parses the NUL-terminated field stream the
// fixed remote probe and lsof -F n0 produce. lsof separates file sets with an
// extra newline outside the NUL-terminated fields; that newline is framing,
// not part of the next field.
func parseFramedOpenFileEvidence(data []byte) (home string, paths []string) {
	for _, field := range bytes.Split(data, []byte{0}) {
		field = bytes.TrimLeft(field, "\n")
		if len(field) < 2 {
			continue
		}
		switch field[0] {
		case 'h':
			home = string(field[1:])
		case 'n':
			if len(field) > 1 {
				paths = append(paths, string(field[1:]))
			}
		}
	}
	return home, paths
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
