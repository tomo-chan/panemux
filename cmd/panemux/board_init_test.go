package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBoardTypeValidationRunsDuringPackageInitialization(t *testing.T) {
	_, thisFile, _, ok := runtime.Caller(0)
	require.True(t, ok)
	root := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", ".."))
	claudeRegistration := filepath.Join(root, "internal", "adapters", "drivers", "claude", "registration.go")
	source, err := os.ReadFile(claudeRegistration)
	require.NoError(t, err)
	const original = "AgmsgType: claudeCodeName"
	require.Contains(t, string(source), original)

	cases := []struct {
		name        string
		replacement string
		wantPanic   string
	}{
		{
			name:        "missing type",
			replacement: `AgmsgType: ""`,
			wantPanic:   `board registration "claude" has invalid agmsg type ""`,
		},
		{
			name:        "malformed type",
			replacement: `AgmsgType: "BAD"`,
			wantPanic:   `board registration "claude" has invalid agmsg type "BAD"`,
		},
		{
			name:        "duplicate type",
			replacement: `AgmsgType: "codex"`,
			wantPanic:   `board registration "codex" duplicates agmsg type "codex" used by "claude"`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			mutated := strings.Replace(string(source), original, tc.replacement, 1)
			require.NotEqual(t, string(source), mutated)
			mutatedFile, err := os.CreateTemp(tmp, "registration-*.go")
			require.NoError(t, err)
			_, err = mutatedFile.WriteString(mutated)
			require.NoError(t, err)
			require.NoError(t, mutatedFile.Close())
			mutatedPath := mutatedFile.Name()
			overlay, err := json.Marshal(map[string]map[string]string{
				"Replace": {claudeRegistration: mutatedPath},
			})
			require.NoError(t, err)
			overlayPath := filepath.Join(tmp, "overlay.json")
			require.NoError(t, os.WriteFile(overlayPath, overlay, 0o600))

			cmd := exec.Command( //nolint:gosec // fixed arguments plus this test's temporary overlay
				"go", "run", "-overlay", overlayPath, "./cmd/panemux", "--version",
			)
			cmd.Dir = root
			output, err := cmd.CombinedOutput()
			require.Error(t, err, "overlaid package initialization must reject the invalid registration:\n%s", output)
			assert.Contains(t, string(output), "panic: agent board registrations: "+tc.wantPanic)
		})
	}
}
