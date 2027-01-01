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

const cursorFileMode os.FileMode = 0600

// CursorSnapshot is the durable receive position owned by one host's
// Publisher. RowHash proves that the opaque row ID still denotes the same row;
// EmptyHistory distinguishes a valid initialization over an empty history
// from an uninitialized position.
type CursorSnapshot struct {
	Team         string `json:"team"`
	RowID        string `json:"row_id,omitempty"`
	RowHash      string `json:"row_hash,omitempty"`
	EmptyHistory bool   `json:"empty_history,omitempty"`
}

func (c CursorSnapshot) valid() bool {
	if c.Team == "" {
		return false
	}
	if c.EmptyHistory {
		return c.RowID == "" && c.RowHash == ""
	}
	return c.RowID != "" && c.RowHash != ""
}

// CursorStore is the Publisher's durable receive-position port. The boolean
// reports that a syntactically complete snapshot exists; read/decode failures
// are recovery inputs for Publisher rather than a reason to stop relaying.
type CursorStore interface {
	Load() (CursorSnapshot, bool, error)
	Save(CursorSnapshot) error
}

// FileCursorStore stores CursorSnapshot as one private atomic JSON file.
type FileCursorStore struct {
	Path string
}

func (s FileCursorStore) Load() (CursorSnapshot, bool, error) {
	data, err := os.ReadFile(s.Path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return CursorSnapshot{}, false, nil
		}
		return CursorSnapshot{}, false, fmt.Errorf("read relay outbox cursor: %w", err)
	}
	var snapshot CursorSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return CursorSnapshot{}, false, fmt.Errorf("parse relay outbox cursor: %w", err)
	}
	return snapshot, true, nil
}

func (s FileCursorStore) Save(snapshot CursorSnapshot) error {
	data, err := json.Marshal(snapshot)
	//coverage:exempt json.Marshal cannot fail for this string/boolean snapshot
	if err != nil {
		return fmt.Errorf("encode relay outbox cursor: %w", err)
	}
	//nolint:wrapcheck // preserve file step attribution
	return fileops.AtomicWrite(s.Path, data, cursorFileMode, "relay outbox cursor")
}

// OutboxCursorPath returns the durable relay receive-position path for scope
// beneath XDG_STATE_HOME, or ~/.local/state when XDG_STATE_HOME is unset.
func OutboxCursorPath(scope string) (string, error) {
	if scope != AgentScope && scope != ServerScope {
		return "", fmt.Errorf("unknown relay outbox cursor scope %q", scope)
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
	return filepath.Join(base, "panemux", scope, "relay-outbox.json"), nil
}
