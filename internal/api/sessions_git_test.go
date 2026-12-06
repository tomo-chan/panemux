package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"panemux/internal/config"
	"panemux/internal/session"
)

func TestSessionsGitSelectionServesCacheWithoutWaitingForColdLoad(t *testing.T) {
	mgr := session.NewManager()
	mgr.Add(newMockSession("ready"))
	mgr.Add(newMockSession("cold"))
	h := NewHandler(&config.Config{}, mgr, nil, nil)
	t.Cleanup(h.Close)
	h.gitInfoCache.Set("ready", gitInfoResponse{IsGit: true, Branch: "topic"})
	// Simulate an SSH lookup already occupying the singleflight slot.
	started, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	go func() {
		h.gitInfoCache.GetOrLoad(context.Background(), "cold", nil,
			func(context.Context, gitInfoResponse, bool) (gitInfoResponse, bool) {
				close(started)
				<-release
				return gitInfoResponse{}, false
			})
	}()
	<-started
	done := make(chan []map[string]any, 1)
	go func() {
		rr := httptest.NewRecorder()
		h.GetSessions(rr, httptest.NewRequest("GET", "/api/sessions?git_info=ready&git_info=cold", nil))
		var rows []map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &rows)
		done <- rows
	}()
	select {
	case rows := <-done:
		require.Len(t, rows, 2)
		byID := map[string]map[string]any{}
		for _, row := range rows {
			byID[row["id"].(string)] = row
		}
		assert.Equal(t, map[string]any{"is_git": true, "branch": "topic"}, byID["ready"]["git_info"])
		assert.NotContains(t, byID["cold"], "git_info")
	case <-time.After(time.Second):
		t.Fatal("session overview waited for an SSH lookup")
	}
	rr := httptest.NewRecorder()
	h.GetSessions(rr, httptest.NewRequest("GET", "/api/sessions", nil))
	assert.NotContains(t, rr.Body.String(), "git_info")
}

func TestSessionsColdGitLoadAppearsInTheNextOverview(t *testing.T) {
	mgr := session.NewManager()
	mgr.Add(newMockSession("cold"))
	h := NewHandler(&config.Config{}, mgr, nil, nil)
	t.Cleanup(h.Close)
	request := func() string {
		rr := httptest.NewRecorder()
		h.GetSessions(rr, httptest.NewRequest("GET", "/api/sessions?git_info=cold", nil))
		return rr.Body.String()
	}
	assert.NotContains(t, request(), "git_info")
	h.gitInfoCache.Wait()
	assert.Contains(t, request(), `"git_info":{"is_git":false}`)
}
