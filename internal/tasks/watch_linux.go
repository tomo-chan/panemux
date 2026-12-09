//go:build linux

package tasks

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// listProcs reads the user's processes from /proc.
func listProcs() ([]watchedProc, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, fmt.Errorf("read /proc: %w", err)
	}
	uid := uint32(os.Getuid()) //nolint:gosec // G115: a uid fits uint32
	var procs []watchedProc
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if st, ok := info.Sys().(*syscall.Stat_t); !ok || st.Uid != uid {
			continue
		}
		stat, err := os.ReadFile("/proc/" + e.Name() + "/stat")
		if err != nil {
			continue
		}
		if start, ok := procStartTime(string(stat)); ok {
			procs = append(procs, watchedProc{pid: pid, start: start})
		}
	}
	return procs, nil
}

// procStartTime is field 22 of /proc/<pid>/stat, counted after the command
// name, which is parenthesized and may hold spaces.
func procStartTime(stat string) (int64, bool) {
	end := strings.LastIndexByte(stat, ')')
	if end < 0 {
		return 0, false
	}
	fields := strings.Fields(stat[end+1:])
	if len(fields) < 20 {
		return 0, false
	}
	start, err := strconv.ParseInt(fields[19], 10, 64)
	return start, err == nil
}

// procArgs is a process's command line, its arguments joined by spaces as
// ps prints them.
func procArgs(p watchedProc) (string, error) {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(p.pid) + "/cmdline")
	if err != nil {
		return "", fmt.Errorf("read arguments of %d: %w", p.pid, err)
	}
	return strings.TrimSpace(strings.ReplaceAll(string(raw), "\x00", " ")), nil
}
