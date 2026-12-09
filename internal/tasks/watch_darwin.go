//go:build darwin

package tasks

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// listProcs reads the user's processes from the kernel's process table.
func listProcs() ([]watchedProc, error) {
	kinfos, err := unix.SysctlKinfoProcSlice("kern.proc.uid", os.Getuid())
	if err != nil { //coverage:exempt the kernel does not refuse a process's own uid table
		return nil, fmt.Errorf("read process table: %w", err)
	}
	procs := make([]watchedProc, 0, len(kinfos))
	for i := range kinfos {
		p := &kinfos[i].Proc
		procs = append(procs, watchedProc{pid: int(p.P_pid), start: p.P_starttime.Sec*1_000_000 + int64(p.P_starttime.Usec)})
	}
	return procs, nil
}

// procArgs is a process's command line, its arguments joined by spaces as
// ps prints them.
func procArgs(p watchedProc) (string, error) {
	buf, err := unix.SysctlRaw("kern.procargs2", p.pid)
	if err != nil {
		return "", fmt.Errorf("read arguments of %d: %w", p.pid, err)
	}
	return parseProcArgs2(buf), nil
}
