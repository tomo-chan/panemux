package ports

import "time"

// TaskSummaryEntry is one saved task summary: the answer, the metadata that
// tells whether it is still current, and when the task was last listed. It
// never carries the conversation or excerpt the answer was made from.
type TaskSummaryEntry struct {
	SummarizedAt time.Time `json:"summarized_at"`
	// LastSeen is when the dashboard last listed the task, which decides how
	// long the summary is kept.
	LastSeen  time.Time `json:"last_seen"`
	Host      string    `json:"host"`
	Agent     string    `json:"agent"`
	SessionID string    `json:"session_id"`
	Text      string    `json:"text"`
	// InputHash identifies the excerpt the answer was made from, and
	// Summarizer the source, runner and shared pipeline that made it.
	InputHash  string   `json:"input_hash"`
	Summarizer string   `json:"summarizer"`
	Remaining  []string `json:"remaining"`
	// UnexpectedModel is the model that answered when it was not the one
	// asked for.
	UnexpectedModel string         `json:"unexpected_model,omitempty"`
	Log             TaskSummaryLog `json:"log"`
}

// TaskSummaryLog is the conversation log version a saved summary was last
// found current for.
type TaskSummaryLog struct {
	File    string `json:"file,omitempty"`
	ModTime int64  `json:"mod_time"`
	Size    int64  `json:"size"`
}

// SummarySessionValidation is what the summary owner knows about one stored
// agent-and-session pair. Unknown means the agent has no summary source in
// this build; such an entry is kept but not shown. Valid and Invalid are the
// source's answer for an agent it owns.
type SummarySessionValidation int

const (
	SummarySessionUnknown SummarySessionValidation = iota
	SummarySessionInvalid
	SummarySessionValid
)

// SummarySessionValidator validates a stored session ID with the summary
// source that owns its agent. The store applies the generic stored-value
// rules itself; this callback supplies only the source-specific answer.
type SummarySessionValidator func(agentName, sessionID string) SummarySessionValidation

// TaskSummaryStore is the task summary persistence port. Load reads the
// stored entries once, moving an unusable file aside and returning the name
// it used in moved. Save writes one generation of the in-memory set; a save
// that arrives after a newer generation was attempted is dropped. Err is why
// summaries are not being saved, or nil while they are.
type TaskSummaryStore interface {
	Load(now time.Time, validate SummarySessionValidator) (entries []TaskSummaryEntry, moved string, err error)
	Save(generation uint64, entries []TaskSummaryEntry) error
	Err() error
}
