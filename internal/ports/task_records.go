package ports

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ErrInvalidTaskRecord wraps every reason a task record is refused for what
// it contains rather than for failing to store it.
var ErrInvalidTaskRecord = errors.New("invalid task record")

const (
	// MaxTaskLabels is how many labels one task can carry.
	MaxTaskLabels = 20
	// MaxTaskLabelLength is the longest label, in characters.
	MaxTaskLabelLength = 32
)

var validAgentID = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

// ValidAgentID reports whether id has the shape of an agent ID. It does not
// say whether the ID is registered: stored data may name an agent this build
// does not know.
func ValidAgentID(id string) bool { return validAgentID.MatchString(id) }

// TaskRecordKey identifies the task a record belongs to. The same session ID
// on two hosts, or under two agents, is two tasks.
type TaskRecordKey struct {
	Host      string
	Agent     string
	SessionID string
}

// TaskRecord is what a person recorded about one task.
type TaskRecord struct {
	// Host is the ssh_connections key, or "" for the panemux host.
	Host      string   `json:"host"`
	Agent     string   `json:"agent"`
	SessionID string   `json:"session_id"`
	Labels    []string `json:"labels,omitempty"`
	Done      bool     `json:"done,omitempty"`
}

// Key is the task the record belongs to.
func (r TaskRecord) Key() TaskRecordKey {
	return TaskRecordKey{Host: r.Host, Agent: r.Agent, SessionID: r.SessionID}
}

// TaskRecordStore is the task record persistence port. Records returns the
// records the caller may serve, keyed by task; Put replaces one record after
// normalizing its labels, removing it when it carries neither Done nor
// labels, and returns the record as stored.
type TaskRecordStore interface {
	Records() (map[TaskRecordKey]TaskRecord, error)
	Put(TaskRecord) (TaskRecord, error)
}

// NormalizeTaskLabels trims each label and drops repeats, keeping the order
// the labels were given in. It refuses a label that is empty, longer than
// MaxTaskLabelLength characters, not UTF-8, or carrying a control character,
// an invisible format character or a line or paragraph separator, and more
// than MaxTaskLabels distinct labels. No labels is nil.
func NormalizeTaskLabels(labels []string) ([]string, error) {
	var out []string
	seen := make(map[string]bool, len(labels))
	for _, raw := range labels {
		label := strings.TrimSpace(raw)
		if err := validateTaskLabel(label); err != nil {
			return nil, err
		}
		if seen[label] {
			continue
		}
		seen[label] = true
		out = append(out, label)
	}
	if len(out) > MaxTaskLabels {
		return nil, fmt.Errorf("%w: more than %d labels", ErrInvalidTaskRecord, MaxTaskLabels)
	}
	return out, nil
}

func validateTaskLabel(label string) error {
	if label == "" {
		return fmt.Errorf("%w: label is empty", ErrInvalidTaskRecord)
	}
	if !utf8.ValidString(label) {
		return fmt.Errorf("%w: label %q is not valid UTF-8", ErrInvalidTaskRecord, label)
	}
	if utf8.RuneCountInString(label) > MaxTaskLabelLength {
		return fmt.Errorf("%w: label %q is longer than %d characters", ErrInvalidTaskRecord, label, MaxTaskLabelLength)
	}
	if strings.IndexFunc(label, unicode.IsControl) >= 0 {
		return fmt.Errorf("%w: label %q contains a control character", ErrInvalidTaskRecord, label)
	}
	// Format characters (zero-width spaces, direction overrides) and line or
	// paragraph separators would make a label look empty, look like another
	// label, or reorder the text shown after it.
	if strings.IndexFunc(label, isInvisibleTaskLabelFormatting) >= 0 {
		return fmt.Errorf("%w: label %q contains an invisible format character", ErrInvalidTaskRecord, label)
	}
	return nil
}

func isInvisibleTaskLabelFormatting(r rune) bool {
	return unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)
}
