package relay

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"panemux/internal/fileops"
	"panemux/internal/homedir"
)

const writeLogFileMode os.FileMode = 0600

const (
	// AgentScope is the relay write-log scope owned by panemux-agent.
	AgentScope = "agent"
	// ServerScope is the relay write-log scope owned by the panemux server for
	// its own host. The separate scopes keep one state file from having two
	// process owners when both programs run on one machine.
	ServerScope = "server"
)

// WriteLogPath returns the durable relay write-log path for scope beneath
// XDG_STATE_HOME, or ~/.local/state when XDG_STATE_HOME is unset.
func WriteLogPath(scope string) (string, error) {
	if scope != AgentScope && scope != ServerScope {
		return "", fmt.Errorf("unknown relay write-log scope %q", scope)
	}
	base := os.Getenv("XDG_STATE_HOME")
	if base == "" {
		home, err := homedir.Dir()
		if err != nil {
			return "", fmt.Errorf("resolving relay state home: %w", err)
		}
		base = filepath.Join(home, ".local", "state")
	}
	if !filepath.IsAbs(base) {
		return "", errors.New("relay state home must be absolute")
	}
	return filepath.Join(base, "panemux", scope, "relay-writes.json"), nil
}

// WriteRecord is the destination tuple and source row position of one
// completed write. The body is represented by its SHA-256 digest and byte
// length so the durable dedupe window does not become a second message store.
type WriteRecord struct {
	RowID      string `json:"row_id"`
	Team       string `json:"team"`
	From       string `json:"from"`
	To         string `json:"to"`
	BodySHA256 string `json:"body_sha256"`
	BodyLength int    `json:"body_length"`
}

// WriteIntent is a write whose agmsg outcome is not yet recorded. Body is
// retained only here because it is needed to retry an unproven write.
// BaselineID is the newest destination row visible before the first send
// attempt.
type WriteIntent struct {
	Body       string `json:"body"`
	BaselineID string `json:"baseline_id"`
	WriteRecord
}

// writtenRecordLimit bounds the completed rows retained for one source stream.
// The transitional internal/board caller can replay a 1000-row cold-start batch
// when it crashes before persisting that batch's cursor, so the bound leaves a
// small margin over that caller's largest batch while keeping the file finite.
const writtenRecordLimit = 1024

// SourceState is the durable dedupe state for one source host/team stream.
// Completed rows are retained oldest-to-newest up to writtenRecordLimit, plus
// at most one unresolved intent. Rows evicted by the bound are outside the
// duplicate-suppression window.
type SourceState struct {
	Intent  *WriteIntent  `json:"intent,omitempty"`
	Written []WriteRecord `json:"written,omitempty"`
}

// WriteLogState is the persisted Sink state. The nested map key shape avoids
// delimiter collisions in host and team names.
type WriteLogState struct {
	Sources map[string]map[string]*SourceState `json:"sources,omitempty"`
}

func emptyWriteLogState() WriteLogState {
	return WriteLogState{Sources: map[string]map[string]*SourceState{}}
}

// WriteLog is the Sink's durable state port.
type WriteLog interface {
	Load() (WriteLogState, error)
	Save(WriteLogState) error
}

// FileWriteLog stores WriteLogState as one private atomic JSON file.
type FileWriteLog struct {
	Path string
}

func (l FileWriteLog) Load() (WriteLogState, error) {
	data, err := os.ReadFile(l.Path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return emptyWriteLogState(), nil
		}
		return WriteLogState{}, fmt.Errorf("read relay write log: %w", err)
	}
	var state WriteLogState
	if err := json.Unmarshal(data, &state); err != nil {
		return WriteLogState{}, fmt.Errorf("parse relay write log: %w", err)
	}
	if state.Sources == nil {
		state.Sources = map[string]map[string]*SourceState{}
	}
	for _, byTeam := range state.Sources {
		for _, source := range byTeam {
			if source == nil {
				continue
			}
			if source.Intent != nil {
				source.Intent.Body = CanonicalBody(source.Intent.Body)
			}
		}
	}
	return state, nil
}

func (l FileWriteLog) Save(state WriteLogState) error {
	data, err := json.Marshal(state)
	//coverage:exempt json.Marshal cannot fail for this state tree of strings and nested maps
	if err != nil {
		return fmt.Errorf("encode relay write log: %w", err)
	}
	//nolint:wrapcheck // preserve file step attribution
	return fileops.AtomicWrite(l.Path, data, writeLogFileMode, "relay write log")
}
