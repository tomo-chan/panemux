package hosttools

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAutomaticCodexHookFailureLogStaysOnOneLine(t *testing.T) {
	tool := &fakeTool{state: &State{Status: Outdated}, fail: errors.New("first line\nsecond line")}
	var logs []string
	s := New(Options{
		Tools:         map[ID]Tool{CodexHookTool: tool},
		CodexHookAuto: NewCodexHookAutoStore(filepath.Join(t.TempDir(), "codex-hook.json")),
		Logf:          func(format string, args ...any) { logs = append(logs, fmt.Sprintf(format, args...)) },
	})
	defer s.Close()
	require.NoError(t, s.SetCodexHookAuto("", true))

	_, err := s.Check(context.Background(), CodexHookTool, "")
	require.NoError(t, err)
	require.Equal(t,
		[]string{`codex hook: updating it by itself on the panemux host failed: "first line\nsecond line"`}, logs)
}
