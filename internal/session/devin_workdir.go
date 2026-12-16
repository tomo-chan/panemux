package session

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"panemux/internal/homedir"
)

// validDevinSessionID is the session-ID shape Devin CLI uses for its lock
// file names. It is also the only text interpolated into the SQLite query.
var validDevinSessionID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,127}$`)

var queryDevinSessionCWDFn = queryDevinSessionCWD

// devinSessionForPID finds the lock file recording pid or its `devin acp`
// descendant, then reads the session's recorded working directory when the
// local SQLite database is available.
func (localWorkdirHost) devinSessionForPID(pid int) (string, string, error) {
	homeDir, err := homedir.Dir()
	if err != nil {
		return "", "", fmt.Errorf("resolve home dir for devin session: %w", err)
	}

	processes, err := listProcessesFn()
	if err != nil {
		return "", "", fmt.Errorf("list processes for devin session: %w", err)
	}
	candidatePIDs := map[int]bool{}
	for _, candidate := range descendantPIDs(processes, pid) {
		candidatePIDs[candidate] = true
	}

	locksDir := filepath.Join(homeDir, ".local", "share", "devin", "cli", "session_locks")
	entries, err := os.ReadDir(locksDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", "", nil
		}
		return "", "", fmt.Errorf("read devin session locks dir %q: %w", locksDir, err)
	}

	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".lock" {
			continue
		}
		sessionID := strings.TrimSuffix(entry.Name(), ".lock")
		if !validDevinSessionID.MatchString(sessionID) {
			continue
		}
		data, err := readFileFn(filepath.Join(locksDir, entry.Name()))
		if err != nil {
			continue
		}
		lockPID, err := strconv.Atoi(strings.TrimSpace(string(data)))
		if err != nil || !candidatePIDs[lockPID] {
			continue
		}

		cwd, err := devinSessionCWD(homeDir, sessionID)
		if err != nil {
			return "", "", err
		}
		return sessionID, cwd, nil
	}
	return "", "", nil
}

func devinSessionCWD(homeDir, sessionID string) (string, error) {
	if !validDevinSessionID.MatchString(sessionID) {
		return "", errors.New("invalid devin session ID")
	}
	dbPath := filepath.Join(homeDir, ".local", "share", "devin", "cli", "sessions.db")
	if _, err := os.Stat(dbPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("stat devin sessions db %q: %w", dbPath, err)
	}

	query := "SELECT working_directory FROM sessions WHERE id = '" + sessionID + "' AND hidden = 0 LIMIT 1"
	cwd, err := queryDevinSessionCWDFn(dbPath, query)
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", nil
		}
		return "", fmt.Errorf("query devin session working directory: %w", err)
	}
	return cwd, nil
}

// queryDevinSessionCWD runs sqlite3 without a shell. stdin is nil, so the
// process reads /dev/null; the query text is constant apart from a session ID
// already constrained to validDevinSessionID.
func queryDevinSessionCWD(dbPath, query string) (string, error) {
	out, err := exec.Command("sqlite3", "-readonly", dbPath, query).Output()
	if err != nil {
		return "", err
	}
	line := strings.TrimSuffix(string(out), "\n")
	return strings.TrimSuffix(line, "\r"), nil
}
