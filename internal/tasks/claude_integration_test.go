package tasks

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/agent"
	"panemux/internal/homedir"
	"panemux/internal/ports"
)

// Two logs of one session changed in the same second: the fetch reads the
// one whose version the collection reports, so the summary is keyed on the
// log it was made from.
//
//efficacy:exempt isolates the test from unrelated host processes (issue #408); transcript keying predates this branch
func TestRunLocal_TranscriptScriptReadsTheLogTheCollectionKeysOn(t *testing.T) {
	home := t.TempDir()
	homedir.SetForTest(t, home)
	isolateEmptyProcesses(t)
	short := filepath.Join(home, ".claude", "projects", "a-dir", "same.jsonl")
	long := filepath.Join(home, ".claude", "projects", "z-dir", "same.jsonl")
	for path, text := range map[string]string{short: "A-short", long: "Z-longer-text"} {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(userLine(text)+"\n"), 0o600))
	}
	for _, order := range [][2]string{{short, long}, {long, short}} {
		second := time.Now().Truncate(time.Second)
		for _, path := range order {
			require.NoError(t, os.Chtimes(path, second, second))
		}

		out, err := runLocal(context.Background(), collectScript)
		require.NoError(t, err)
		raw, err := parseCollectOutput(out, collectPlan.full)
		require.NoError(t, err)
		task := findTask(t, buildTasks("", raw, collectedAt), "local:claude:same")
		require.NotNil(t, task.Log)

		reg, ok := summaryPlan.adapters[agent.Claude]
		require.True(t, ok, "claude has a summary adapter")
		script, err := reg.source.logScript("same", *task.Log)
		require.NoError(t, err)
		out, err = runLocal(context.Background(), script)
		require.NoError(t, err)
		got, err := ports.ParseTranscriptOutput(out)
		require.NoError(t, err)
		assert.Equal(t, task.Log.Size, int64(len(got.Head)), "the fetched log is the one the collection keyed")
	}
}
