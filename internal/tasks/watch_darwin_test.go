//go:build darwin

package tasks

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// A process's start is its start time in microseconds since the epoch, so
// a reused PID with a later start is a different process.
func TestListProcs_StartIsMicrosecondsSinceEpoch(t *testing.T) {
	k, err := unix.SysctlKinfoProc("kern.proc.pid", os.Getpid())
	require.NoError(t, err)
	want := k.Proc.P_starttime.Sec*1_000_000 + int64(k.Proc.P_starttime.Usec)
	procs, err := listProcs()
	require.NoError(t, err)
	for _, p := range procs {
		if p.pid == os.Getpid() {
			require.Equal(t, want, p.start)
			return
		}
	}
	t.Fatal("this process is not listed")
}
