package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/adapters/store"
	"panemux/internal/agent"
	"panemux/internal/app"
	"panemux/internal/hostexec"
	"panemux/internal/ports"
	"panemux/internal/session"
)

// summaryCollection is a panemux host with an idle claude session "idle-s"
// and a stopped session "stopped-s", each with a conversation log.
func summaryCollection() []byte {
	return withAllSections([]byte(strings.Join([]string{
		"::panemux-tasks v2",
		"::now 1000",
		"::section claude/state",
		"::file 7.json",
		`{"pid":7,"sessionId":"idle-s","cwd":"/workspace/user/project","status":"idle","statusUpdatedAt":990000}`,
		"::section ps",
		"7 1 claude",
		"::section tmux",
		"::section cwd",
		"::section claude/transcripts",
		"995\tidle-s.jsonl\t\t120",
		"900\tstopped-s.jsonl\t\t80",
		"::end",
	}, "\n") + "\n"))
}

func summaryLog() []byte {
	body := `{"type":"user","message":{"role":"user","content":"Fix the flaky test"}}` + "\n"
	return []byte("::panemux-transcript v1 " + strconv.Itoa(len(body)) + "\n" + body + "\n::end\n")
}

type countingSummarizer struct {
	calls int
	mu    sync.Mutex
}

func (c *countingSummarizer) summarize(context.Context, string) (ports.Summary, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls++
	return ports.Summary{Text: "Fixing a flaky test.", Remaining: []string{"Run make check"}}, nil
}

func (c *countingSummarizer) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

// useSummaryTaskService gives h a collector whose panemux host lists
// summaryCollection and serves summaryLog, and whose summaries are made by
// summarizer.
func useSummaryTaskService(t *testing.T, h *Handler, summarizer *countingSummarizer) {
	t.Helper()
	options := taskServiceTestOptions{
		Hosts:       h.taskHostNames,
		Summarizers: map[agent.ID]ports.SummarizeFunc{agent.Claude: summarizer.summarize},
	}
	dial := func(string) (hostexec.Conn, error) { return nil, errors.New("unreachable") }
	runLocal := func(_ context.Context, script string) ([]byte, error) {
		if strings.Contains(script, "::panemux-transcript") {
			return summaryLog(), nil
		}
		return summaryCollection(), nil
	}
	h.SetTaskService(composedTaskService(options, dial, runLocal, nil))
	t.Cleanup(h.Close)
}

func summaryHandler(t *testing.T, enabled bool) (*Handler, *countingSummarizer) {
	t.Helper()
	cfg := defaultTestConfig()
	cfg.TaskDashboard.Summary.Enabled = enabled
	h := newTestHandler(cfg, session.NewManager())
	h.taskGitLookup = func(context.Context, string, string, bool) *taskGitInfo { return nil }
	useTaskRecords(t, h)
	summarizer := &countingSummarizer{}
	useSummaryTaskService(t, h, summarizer)
	return h, summarizer
}

// Summaries are off unless task_dashboard.summary.enabled is set: nothing is
// summarized and no task carries a summary.
func TestGetTasks_SummariesAreOffUnlessEnabled(t *testing.T) {
	h, summarizer := summaryHandler(t, false)

	resp := getTasks(t, h)
	assert.False(t, resp.SummariesEnabled)
	for _, task := range resp.Tasks {
		assert.Nil(t, task.Summary)
	}
	time.Sleep(50 * time.Millisecond)
	assert.Zero(t, summarizer.count())
}

// With summaries on, an idle task is summarized by the poll and the answer
// comes back on a later poll; the stopped task waits to be asked.
func TestGetTasks_SummarizesAnIdleTask(t *testing.T) {
	h, summarizer := summaryHandler(t, true)

	resp := getTasks(t, h)
	assert.True(t, resp.SummariesEnabled)
	require.NotNil(t, findTaskResponse(t, resp, "local:claude:idle-s").Summary)

	var idle taskResponse
	require.Eventually(t, func() bool {
		idle = findTaskResponse(t, getTasks(t, h), "local:claude:idle-s")
		return idle.Summary != nil && idle.Summary.State == app.SummaryReady
	}, 5*time.Second, 20*time.Millisecond)
	assert.Equal(t, "Fixing a flaky test.", idle.Summary.Text)
	assert.Equal(t, []string{"Run make check"}, idle.Summary.Remaining)
	assert.Nil(t, findTaskResponse(t, getTasks(t, h), "local:claude:stopped-s").Summary)
	assert.Equal(t, 1, summarizer.count(), "polls reuse the summary")
}

func TestGetTasks_SummaryWireFieldNames(t *testing.T) {
	h, _ := summaryHandler(t, true)
	getTasks(t, h)

	var raw map[string]any
	require.Eventually(t, func() bool {
		rec := httptest.NewRecorder()
		setupRouterWithHandler(h).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/tasks", nil))
		raw = nil
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &raw))
		for _, task := range raw["tasks"].([]any) {
			summary, _ := task.(map[string]any)["summary"].(map[string]any)
			if summary != nil && summary["state"] == "ready" {
				return true
			}
		}
		return false
	}, 5*time.Second, 20*time.Millisecond)
	assert.Equal(t, true, raw["summaries_enabled"])
	for _, task := range raw["tasks"].([]any) {
		summary, _ := task.(map[string]any)["summary"].(map[string]any)
		if summary == nil {
			continue
		}
		for _, key := range []string{"state", "text", "remaining", "summarized_at"} {
			assert.Contains(t, summary, key)
		}
	}
}

func postTaskSummary(t *testing.T, h *Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	setupRouterWithHandler(h).ServeHTTP(rec,
		httptest.NewRequest(http.MethodPost, "/api/tasks/summary", strings.NewReader(body)))
	return rec
}

func TestPostTaskSummary(t *testing.T) {
	h, summarizer := summaryHandler(t, true)
	getTasks(t, h)

	rec := postTaskSummary(t, h, `{"host":"","session_id":"stopped-s"}`)
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	var view app.SummaryView
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &view))
	assert.Contains(t, []app.SummaryState{app.SummaryPending, app.SummaryReady}, view.State)

	require.Eventually(t, func() bool {
		stopped := findTaskResponse(t, getTasks(t, h), "local:claude:stopped-s")
		return stopped.Summary != nil && stopped.Summary.State == app.SummaryReady
	}, 5*time.Second, 20*time.Millisecond)
	assert.Equal(t, 2, summarizer.count(), "the idle task by the poll, the stopped one on request")
}

func TestPostTaskSummary_CodexIdentityAndRouting(t *testing.T) {
	const sid = "0f0e0d0c-0b0a-4908-8706-050403020100"
	h, _ := summaryHandler(t, true)
	codex, claude := &countingSummarizer{}, &countingSummarizer{}
	body := `{"type":"session_meta","payload":{"id":"` + sid + `"}}` + "\n" +
		`{"type":"response_item","payload":{"type":"message","role":"user","content":[` +
		`{"type":"input_text","text":"request"}]}}` + "\n"
	options := taskServiceTestOptions{
		Hosts: h.taskHostNames,
		Summarizers: map[agent.ID]ports.SummarizeFunc{
			agent.Claude: claude.summarize,
			agent.Codex:  codex.summarize,
		},
	}
	runLocal := func(_ context.Context, script string) ([]byte, error) {
		if strings.Contains(script, "::panemux-transcript") {
			return []byte("::panemux-transcript v1 " + strconv.Itoa(len(body)) + "\n" + body + "\n::end\n"), nil
		}
		collection := "::panemux-tasks v2\n::now 1000\n::section codex/rollouts\n" +
			"999\t120\trollout-2026-10-08T01-00-00-" + sid + ".jsonl\t\t\"originator\":\"codex-tui\"\n::end\n"
		return withAllSections([]byte(collection)), nil
	}
	h.SetTaskService(composedTaskService(options, nil, runLocal, nil))
	getTasks(t, h)
	rec := postTaskSummary(t, h, `{"host":"","agent":"codex","session_id":"`+sid+`"}`)
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	require.Eventually(t, func() bool { return codex.count() == 1 }, 5*time.Second, 20*time.Millisecond)
	assert.Zero(t, claude.count())
	assert.Equal(t, http.StatusNotFound, postTaskSummary(t, h, `{"host":"","session_id":"`+sid+`"}`).Code)
	bad := postTaskSummary(t, h, `{"host":"","agent":"other","session_id":"`+sid+`"}`)
	assert.Equal(t, http.StatusBadRequest, bad.Code)
	// An agent the registry knows but that does not declare summary.
	assert.Equal(t, http.StatusBadRequest,
		postTaskSummary(t, h, `{"host":"","agent":"cursor","session_id":"`+sid+`"}`).Code)
	assert.Equal(t, http.StatusBadRequest, postTaskSummary(t, h, `{"host":"","agent":"codex","session_id":"abc"}`).Code)
}

func TestPostTaskSummary_AgyIdentityAndRouting(t *testing.T) {
	const sid = "11111111-1111-4111-8111-111111111111"
	h, _ := summaryHandler(t, true)
	agy, claude := &countingSummarizer{}, &countingSummarizer{}
	body := `{"type":"USER_INPUT","content":"request","status":"DONE"}` + "\n"
	options := taskServiceTestOptions{
		Hosts: h.taskHostNames,
		Summarizers: map[agent.ID]ports.SummarizeFunc{
			agent.ID("agy"): agy.summarize,
			agent.Claude:    claude.summarize,
		},
	}
	runLocal := func(_ context.Context, script string) ([]byte, error) {
		if strings.Contains(script, "::panemux-transcript") {
			return []byte("::panemux-transcript v1 " + strconv.Itoa(len(body)) + "\n" + body + "\n::end\n"), nil
		}
		collection := "::panemux-tasks v2\n::now 1000\n::section agy/conversations\n" +
			"999\t" + sid + "\t900 120\t" + `["file:///workspace/user/project"]` + "\n::end\n"
		return withAllSections([]byte(collection)), nil
	}
	h.SetTaskService(composedTaskService(options, nil, runLocal, nil))
	getTasks(t, h)
	rec := postTaskSummary(t, h, `{"host":"","agent":"agy","session_id":"`+sid+`"}`)
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	require.Eventually(t, func() bool { return agy.count() == 1 }, 5*time.Second, 20*time.Millisecond)
	assert.Zero(t, claude.count())
	assert.Equal(t, http.StatusBadRequest, postTaskSummary(t, h, `{"host":"","agent":"agy","session_id":"bad;id"}`).Code)
	assert.Equal(t, http.StatusNotFound,
		postTaskSummary(t, h, `{"host":"","agent":"agy","session_id":"22222222-2222-4222-8222-222222222222"}`).Code)
}

func TestPostTaskSummary_DevinIdentityAndRouting(t *testing.T) {
	const sid = "persistent-boursin"
	h, _ := summaryHandler(t, true)
	devin, claude, codex := &countingSummarizer{}, &countingSummarizer{}, &countingSummarizer{}
	body := `{"role":"user","content":"request","metadata":{"is_user_input":true}}` + "\n"
	options := taskServiceTestOptions{
		Hosts: h.taskHostNames,
		Summarizers: map[agent.ID]ports.SummarizeFunc{
			agent.Claude: claude.summarize,
			agent.Codex:  codex.summarize,
			agent.Devin:  devin.summarize,
		},
	}
	runLocal := func(_ context.Context, script string) ([]byte, error) {
		if strings.Contains(script, "panemux-devin-transcript") {
			return []byte("::panemux-transcript v1 " + strconv.Itoa(len(body)) + "\n" + body + "\n::end\n"), nil
		}
		collection := "::panemux-tasks v2\n::now 1000\n::section devin/sessions\n" +
			"999\t" + sid + "\t900\t0\t0\t0\t/workspace/user/project\n::end\n"
		return withAllSections([]byte(collection)), nil
	}
	h.SetTaskService(composedTaskService(options, nil, runLocal, nil))
	getTasks(t, h)
	rec := postTaskSummary(t, h, `{"host":"","agent":"devin","session_id":"`+sid+`"}`)
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	require.Eventually(t, func() bool { return devin.count() == 1 }, 5*time.Second, 20*time.Millisecond)
	assert.Zero(t, claude.count())
	assert.Zero(t, codex.count())
	assert.Equal(t, http.StatusBadRequest, postTaskSummary(t, h, `{"host":"","agent":"devin","session_id":"bad;id"}`).Code)
	assert.Equal(t, http.StatusNotFound,
		postTaskSummary(t, h, `{"host":"","agent":"devin","session_id":"missing-session"}`).Code)
}

func TestPostTaskSummary_Refusals(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		status  int
		enabled bool
	}{
		{name: "summaries off", body: `{"host":"","session_id":"stopped-s"}`, status: http.StatusConflict},
		{name: "not JSON", body: `x`, status: http.StatusBadRequest, enabled: true},
		{name: "unknown field", body: `{"host":"","session_id":"s","x":1}`, status: http.StatusBadRequest, enabled: true},
		{name: "invalid session ID", body: `{"host":"","session_id":"a b"}`, status: http.StatusBadRequest, enabled: true},
		{name: "not listed", body: `{"host":"","session_id":"nope"}`, status: http.StatusNotFound, enabled: true},
		{
			name: "unknown host", body: `{"host":"gpu-box","session_id":"stopped-s"}`,
			status: http.StatusNotFound, enabled: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, summarizer := summaryHandler(t, tc.enabled)
			getTasks(t, h)
			rec := postTaskSummary(t, h, tc.body)
			assert.Equal(t, tc.status, rec.Code, rec.Body.String())
			time.Sleep(20 * time.Millisecond)
			if !tc.enabled {
				assert.Zero(t, summarizer.count())
			}
		})
	}
}

// Asking for a summary runs claude, so another site's page must not be able
// to ask.
func TestPostTaskSummary_RefusesCrossSiteRequests(t *testing.T) {
	h, summarizer := summaryHandler(t, true)
	req := httptest.NewRequest(http.MethodPost, "/api/tasks/summary",
		strings.NewReader(`{"host":"","session_id":"stopped-s"}`))
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	setupRouterWithHandler(h).ServeHTTP(rec, req)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Zero(t, summarizer.count())
}

// A summary is not started once the dashboard's collector has been closed
// (panemux is shutting down).
func TestPostTaskSummary_AfterCloseIsUnavailable(t *testing.T) {
	h, summarizer := summaryHandler(t, true)
	require.Eventually(t, func() bool {
		idle := findTaskResponse(t, getTasks(t, h), "local:claude:idle-s")
		return idle.Summary != nil && idle.Summary.State == app.SummaryReady
	}, 5*time.Second, 20*time.Millisecond, "the poll's own summary has finished")
	h.Close()

	rec := postTaskSummary(t, h, `{"host":"","session_id":"stopped-s"}`)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	time.Sleep(20 * time.Millisecond)
	assert.Equal(t, 1, summarizer.count())
}

// The production collector saves its summaries (issue #352) in
// ~/.config/panemux/task-summaries.json.
func TestTaskServiceOptions_SavesSummaries(t *testing.T) {
	h := newTestHandler(defaultTestConfig(), session.NewManager())
	t.Cleanup(h.Close)
	assert.NotNil(t, taskServiceOptions(h).SummaryStore)
}

// When summaries cannot be saved the dashboard says why, and only while
// summaries are on.
func TestGetTasks_ReportsWhySummariesAreNotSaved(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		t.Run(strconv.FormatBool(enabled), func(t *testing.T) {
			h, summarizer := summaryHandler(t, enabled)
			// A directory where the file should be cannot be read.
			path := t.TempDir()
			options := taskServiceTestOptions{
				Hosts:        h.taskHostNames,
				Summarizers:  map[agent.ID]ports.SummarizeFunc{agent.Claude: summarizer.summarize},
				SummaryStore: store.NewSummaryStore(path),
				Logf:         func(string, ...any) {},
			}
			dial := func(string) (hostexec.Conn, error) { return nil, errors.New("unreachable") }
			runLocal := func(context.Context, string) ([]byte, error) { return summaryCollection(), nil }
			h.SetTaskService(composedTaskService(options, dial, runLocal, nil))
			resp := getTasks(t, h)
			if enabled {
				assert.Contains(t, resp.SummariesError, "task summary file")
			} else {
				assert.Empty(t, resp.SummariesError)
			}
		})
	}
}
