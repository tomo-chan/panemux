package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	codexdriver "panemux/internal/adapters/drivers/codex"
	"panemux/internal/agent"
	domainagent "panemux/internal/domain/agent"
)

func codexMessage(id, role, text string) string {
	block := "input_text"
	if role == "assistant" {
		block = "output_text"
	}
	raw, _ := json.Marshal(map[string]any{"type": "response_item", "payload": map[string]any{
		"type": "message", "id": id, "role": role, "content": []any{map[string]string{"type": block, "text": text}},
	}})
	return string(raw)
}

func codexTranscript(text string) []byte {
	body := lines(`{"type":"session_meta","payload":{"id":"`+summarySessionID+`"}}`, codexMessage("u", "user", text))
	return transcriptOutput(len(body), string(body))
}

func fakeCodex(t *testing.T, action string) string {
	t.Helper()
	dir := t.TempDir()
	record := filepath.Join(dir, "record")
	script := "#!/bin/sh\n{ pwd; for a in \"$@\"; do printf 'ARG:%s\\n' \"$a\"; done; echo STDIN:; cat; } > '" +
		record + "'\n" + "while [ $# -gt 0 ]; do case \"$1\" in " +
		"--output-last-message) shift; answer=$1;; --output-schema) shift; schema=$1;; esac; shift; done\n" + action + "\n"
	//nolint:gosec // executable test fixture
	require.NoError(t, os.WriteFile(filepath.Join(dir, "codex"), []byte(script), 0o700))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return record
}

func TestSummaries_CodexRoutingStatesAndAgentIsolation(t *testing.T) {
	states := []State{
		domainagent.StateWait, domainagent.StateIdle, domainagent.StateBusy,
		domainagent.StateStop, domainagent.StateUnknown,
	}
	for _, state := range states {
		t.Run(string(state), func(t *testing.T) {
			claude, codex := &fakeSummarizer{result: Summary{Text: "Claude"}}, &fakeSummarizer{result: Summary{Text: "Codex"}}
			s := newTestService(testOptions{RunLocal: func(_ context.Context, script string) ([]byte, error) {
				if strings.Contains(script, ".codex/sessions") {
					return codexTranscript("Codex request"), nil
				}
				return conversationLog("Claude request"), nil
			}, Summarizers: map[agent.ID]SummarizeFunc{agent.Claude: claude.summarize, agent.Codex: codex.summarize}})
			defer s.Close()
			list := []Task{
				{ID: "claude", Agent: AgentClaude, SessionID: summarySessionID,
					State: state, Log: &LogVersion{ModTime: 1, Size: 2}},
				{ID: "codex", Agent: AgentCodex, SessionID: summarySessionID, State: state, Log: &LogVersion{ModTime: 1, Size: 2}},
				{ID: "pid", Agent: AgentCodex, State: domainagent.StateIdle},
			}
			s.rememberSummaryTasks("", list)
			s.Summaries(list)
			s.waitSummaries()
			if state == domainagent.StateIdle || state == domainagent.StateWait {
				assert.Len(t, s.Summaries(list), 2)
			} else {
				assert.Empty(t, s.Summaries(list))
			}
			_, err := s.RequestAgentSummary("", AgentCodex, summarySessionID)
			require.NoError(t, err)
			_, err = s.RequestSummary("", summarySessionID)
			require.NoError(t, err)
			s.waitSummaries()
			views := s.Summaries(list)
			assert.Equal(t, "Codex", views["codex"].Text)
			assert.Equal(t, "Claude", views["claude"].Text)
			assert.NotContains(t, views, "pid")
			assert.Len(t, codex.excerpts, 1)
			assert.Len(t, claude.excerpts, 1)
			list[1].Log = &LogVersion{ModTime: 2, Size: 2}
			views = s.Summaries(list)
			s.waitSummaries()
			if state == domainagent.StateBusy || state == domainagent.StateStop || state == domainagent.StateUnknown {
				assert.True(t, views["codex"].Outdated)
			}
			_, err = s.RequestAgentSummary("", "other", summarySessionID)
			assert.ErrorIs(t, err, ErrInvalidSummary)
		})
	}
}

func TestBuildTasks_CodexLogSelection(t *testing.T) {
	a := codexRollout{Originator: codexOriginatorTUI, SessionID: summarySessionID,
		File: "rollout-2026-10-08T01-00-00-" + summarySessionID + ".jsonl", ModTime: 100, Size: 9}
	b := a
	b.File = "rollout-2026-10-08T02-00-00-" + summarySessionID + ".jsonl"
	b.Size = 10
	for _, running := range []bool{false, true} {
		t.Run(strconv.FormatBool(running), func(t *testing.T) {
			raw := fixtureRaw{Now: 1000, CodexRollouts: []codexRollout{a, b}}.snapshot()
			if running {
				raw.Processes = []process{{PID: 10, Command: "codex"}}
				codexOf(raw).Open = []codexOpenRollout{
					{PID: 10, File: a.File, Rollout: a}, {PID: 10, File: b.File, Rollout: b},
				}
			}
			got := buildTasks("", raw, time.Unix(1000, 0))
			require.Len(t, got, 1)
			require.NotNil(t, got[0].Log)
			assert.Equal(t, b.File, got[0].Log.File)
			assert.Equal(t, int64(10), got[0].Log.Size)
		})
	}
}

func TestSummaries_CodexFIFOReleasesSlots(t *testing.T) {
	fakeCodex(t, `printf x > "$answer"; rm "$answer"; mkfifo "$answer"`)
	runner := codexdriver.Driver{}.NewSummarizer()
	s := newTestService(testOptions{
		RunLocal:       codexTestTranscriptForScript,
		Summarizers:    codexOnly(runner),
		SummaryTimeout: fifoTimeout,
	})
	t.Cleanup(func() {
		s.Close()
		s.waitSummaries()
	})
	var list []Task
	for i := range summaryConcurrency + 1 {
		list = append(list, Task{ID: strconv.Itoa(i), Agent: AgentCodex, State: domainagent.StateIdle,
			SessionID: "12345678-1234-1234-1234-123456789ab" + strconv.Itoa(i),
			Log:       &LogVersion{ModTime: 1, Size: 2}})
	}
	s.rememberSummaryTasks("", list)
	s.Summaries(list)
	done := make(chan struct{})
	go func() { s.waitSummaries(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("FIFO answers retained all summary slots past their deadlines")
	}
	for _, view := range s.Summaries(list) {
		require.Equal(t, SummaryFailed, view.State)
		require.Equal(t, "codex's answer could not be read", view.Error)
	}
	assert.Empty(t, s.summarySlots)
	fakeCodex(t, `printf '%s' '{"summary":"Recovered","remaining":[]}' > "$answer"`)
	_, err := s.RequestAgentSummary("", AgentCodex, list[0].SessionID)
	require.NoError(t, err)
	s.waitSummaries()
	view := s.Summaries(list)[list[0].ID]
	require.Equal(t, SummaryReady, view.State)
	assert.Equal(t, "Recovered", view.Text)
	assert.Empty(t, s.summarySlots)
}

func codexTestTranscriptForScript(_ context.Context, script string) ([]byte, error) {
	_, tail, ok := strings.Cut(script, "sid='")
	if !ok {
		return nil, os.ErrInvalid
	}
	id, _, _ := strings.Cut(tail, "'")
	return []byte(strings.ReplaceAll(string(codexTranscript("request")), summarySessionID, id)), nil
}

func codexOnly(runner SummarizeFunc) map[agent.ID]SummarizeFunc {
	return map[agent.ID]SummarizeFunc{agent.Codex: runner}
}

// fifoTimeout bounds each summary in TestSummaries_CodexFIFOReleasesSlots.
const fifoTimeout = 2 * time.Second
