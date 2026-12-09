//go:build darwin || linux

package tasks

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/homedir"
)

// The process table holds this test binary, and its command line names it.
func TestListProcs_FindsThisProcessAndItsArguments(t *testing.T) {
	procs, err := listProcs()
	require.NoError(t, err)
	var self *watchedProc
	for i := range procs {
		if procs[i].pid == os.Getpid() {
			self = &procs[i]
		}
	}
	require.NotNil(t, self, "this process is in the table")
	assert.Positive(t, self.start)

	args, err := procArgs(*self)
	require.NoError(t, err)
	assert.Contains(t, args, filepath.Base(os.Args[0]))

	_, err = procArgs(watchedProc{pid: -1})
	assert.Error(t, err)
}

// BenchmarkChangeGate_RealHost measures one look of the local gate on the
// machine running it: the process table, the command lines of processes it
// has not seen, and the watched paths. It is what replaces the live script
// while nothing changes (issue #595).
func BenchmarkChangeGate_RealHost(b *testing.B) {
	home, err := homedir.Dir()
	if err != nil {
		b.Skip("no home directory")
	}
	g := newLocalGate(home, time.Now)
	g.changed()
	b.ResetTimer()
	for range b.N {
		g.changed()
	}
}
