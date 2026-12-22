package app

import (
	"strings"
	"time"

	storeadapter "panemux/internal/adapters/store"
	"panemux/internal/ports"
)

// The service persistence tests write and inspect the summary file in its
// current format. The format itself is owned and pinned by
// internal/adapters/store's tests; these local declarations keep this file's
// service-level fixtures explicit without making the task application import the
// adapter in production.
type storedSummary = ports.TaskSummaryEntry
type storedLog = ports.TaskSummaryLog

type summaryStoreFile struct {
	Summaries []storedSummary `json:"summaries"`
	Version   int             `json:"version"`
}

const (
	summaryStoreFileVersion = 1
	summaryStoreBadTime     = "20060102T150405Z"
)

func storedSummaryKeyOf(entry storedSummary) summaryKey {
	return summaryKey{host: entry.Host, agent: entry.Agent, sessionID: entry.SessionID}
}

func newTestSummaryStore(path string) *storeadapter.SummaryStore {
	return storeadapter.NewSummaryStore(path)
}

func sampleStoredSummary(host, agentName, sessionID string) storedSummary {
	now := time.Date(2026, 10, 10, 12, 0, 0, 0, time.UTC)
	return storedSummary{
		Host:         host,
		Agent:        agentName,
		SessionID:    sessionID,
		Text:         "Fixing a race.",
		Remaining:    []string{"Run make check"},
		SummarizedAt: now.Add(-time.Hour),
		InputHash:    strings.Repeat("ab", 32),
		Summarizer:   summaryPlan.summarizerVersion(agentName),
		Log:          storedLog{ModTime: 990, Size: 100},
		LastSeen:     now,
	}
}
