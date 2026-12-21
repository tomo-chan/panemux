package store

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"panemux/internal/fileops"
	"panemux/internal/homedir"
	"panemux/internal/ports"
)

// What a person records about a task on the dashboard — that it is done, and
// the labels it carries. Records live on the panemux host in one file,
// whichever host the task runs on, and are kept until a person clears them.
// Only tasks with a session ID can carry a record; a pid is reused after the
// process exits, so a record keyed by one would move to an unrelated task.

const (
	recordsFileName = "tasks.json"
	// recordsFileMode keeps the file private to the operator, like every
	// other file panemux writes under ~/.config/panemux.
	recordsFileMode os.FileMode = 0600
	// recordsFileVersion is the only format this build reads or writes. A
	// file with another version is refused rather than overwritten.
	recordsFileVersion = 1
)

var validRecordSessionID = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// AgentRecordStatus is what the composition root knows about an agent named
// in a record. Registered separates a registered agent that lists no tasks
// from an unknown ID; CollectsTasks is whether its records may be written and
// served. The store itself does not know the registry.
type AgentRecordStatus struct {
	Registered    bool
	CollectsTasks bool
}

// RecordPolicy resolves an agent ID to its record status. It is evaluated
// for every file read and write, so a composition that can change its answer
// does not need to replace the store.
type RecordPolicy func(agentName string) AgentRecordStatus

// recordsFile is the file as read and written. Each record is kept as its
// JSON so a kept record is written back with every field it had, those this
// build does not know included.
type recordsFile struct {
	Records []json.RawMessage `json:"records"`
	Version int               `json:"version"`
}

// keptRecord is a record of an agent that does not collect tasks, as read.
type keptRecord struct {
	key ports.TaskRecordKey
	raw json.RawMessage
}

// RecordStore reads and writes the task record file. It serves from memory
// while the file's modification time and size are what it last read or wrote,
// and reads the file again when they are not, so an edit made by hand while
// panemux runs is neither hidden nor undone by the next save. A file it could
// not read is tried again on the next use, and until it is read every write
// fails, so a file it does not understand is never replaced. A symlink at the
// path is written through, not replaced.
//
// A record of an agent the policy does not mark CollectsTasks is kept as it
// was read and written back with the rest, but not served.
type RecordStore struct {
	policy RecordPolicy

	records map[ports.TaskRecordKey]ports.TaskRecord
	kept    []keptRecord
	path    string
	seen    recordsFileStamp
	mu      sync.Mutex
}

// recordsFileStamp is what tells an unchanged file from one edited since.
type recordsFileStamp struct {
	modTime time.Time
	size    int64
	exists  bool
}

func statRecordsFile(path string) (recordsFileStamp, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return recordsFileStamp{}, nil
	}
	if err != nil {
		return recordsFileStamp{}, fmt.Errorf("reading task record file: %w", err)
	}
	return recordsFileStamp{modTime: info.ModTime(), size: info.Size(), exists: true}, nil
}

// NewRecordStore returns a store for the file at path, or for
// DefaultRecordsPath when path is "". policy decides which agents' records
// are written and served; records of every other well-formed agent ID are
// preserved but not served.
func NewRecordStore(path string, policy RecordPolicy) *RecordStore {
	return &RecordStore{path: path, policy: policy}
}

// DefaultRecordsPath returns ~/.config/panemux/tasks.json.
func DefaultRecordsPath() (string, error) {
	home, err := homedir.Dir()
	if err != nil {
		return "", fmt.Errorf("getting home directory: %w", err)
	}
	return filepath.Join(home, ".config", "panemux", recordsFileName), nil
}

// Records returns every servable record, keyed by task. The map and its
// records are the caller's to change.
func (s *RecordStore) Records() (map[ports.TaskRecordKey]ports.TaskRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadLocked(); err != nil {
		return nil, err
	}
	out := make(map[ports.TaskRecordKey]ports.TaskRecord, len(s.records))
	for key, rec := range s.records {
		out[key] = cloneRecord(rec)
	}
	return out, nil
}

// Put replaces the record of rec's task with rec, after normalizing its
// labels, and writes the file. A record that is neither done nor labeled is
// removed. It returns the record as stored.
func (s *RecordStore) Put(rec ports.TaskRecord) (ports.TaskRecord, error) {
	if err := s.validateWriteKey(rec.Key()); err != nil {
		return ports.TaskRecord{}, err
	}
	labels, err := ports.NormalizeTaskLabels(rec.Labels)
	if err != nil {
		return ports.TaskRecord{}, err //nolint:wrapcheck // preserve record validation errors
	}
	rec.Labels = labels

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadLocked(); err != nil {
		return ports.TaskRecord{}, err
	}
	next := maps.Clone(s.records)
	if emptyRecord(rec) {
		delete(next, rec.Key())
	} else {
		next[rec.Key()] = cloneRecord(rec)
	}
	if err := s.writeLocked(next); err != nil {
		return ports.TaskRecord{}, err
	}
	s.records = next
	return cloneRecord(rec), nil
}

func emptyRecord(rec ports.TaskRecord) bool {
	return !rec.Done && len(rec.Labels) == 0
}

func cloneRecord(rec ports.TaskRecord) ports.TaskRecord {
	if rec.Labels != nil {
		rec.Labels = append([]string(nil), rec.Labels...)
	}
	return rec
}

func (s *RecordStore) resolvePathLocked() (string, error) {
	if s.path == "" {
		path, err := DefaultRecordsPath()
		if err != nil {
			return "", err
		}
		s.path = path
	}
	return s.path, nil
}

func (s *RecordStore) loadLocked() error {
	path, err := s.resolvePathLocked()
	if err != nil {
		return err
	}
	stamp, err := statRecordsFile(path)
	if err != nil {
		s.records = nil
		return err
	}
	if s.records != nil && stamp == s.seen {
		return nil
	}
	records, kept, err := s.readFile(path)
	if err != nil {
		s.records, s.kept = nil, nil
		return err
	}
	s.records, s.kept, s.seen = records, kept, stamp
	return nil
}

// readFile reads the records of collectible agents, normalized, and the
// records of other agents as they are, every field included. Both are
// validated the same way: an agent that is not an ID, a session ID or label
// that is invalid, or a repeated record makes the whole file unreadable.
func (s *RecordStore) readFile(path string) (map[ports.TaskRecordKey]ports.TaskRecord, []keptRecord, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[ports.TaskRecordKey]ports.TaskRecord{}, nil, nil
		}
		return nil, nil, fmt.Errorf("reading task record file: %w", err)
	}
	var file recordsFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, nil, fmt.Errorf("parsing task record file: %w", err)
	}
	if file.Version != recordsFileVersion {
		return nil, nil, fmt.Errorf("unsupported task record file version %d", file.Version)
	}
	records := make(map[ports.TaskRecordKey]ports.TaskRecord, len(file.Records))
	var kept []keptRecord
	seen := make(map[ports.TaskRecordKey]bool, len(file.Records))
	for _, raw := range file.Records {
		var rec ports.TaskRecord
		if err := json.Unmarshal(raw, &rec); err != nil {
			return nil, nil, fmt.Errorf("parsing task record file: %w", err)
		}
		if err := validateStoredRecordKey(rec.Key()); err != nil {
			return nil, nil, fmt.Errorf("task record file: %w", err)
		}
		if seen[rec.Key()] {
			return nil, nil, fmt.Errorf("task record file: duplicate task record for %s session %s", rec.Agent, rec.SessionID)
		}
		seen[rec.Key()] = true
		labels, err := ports.NormalizeTaskLabels(rec.Labels)
		if err != nil {
			return nil, nil, fmt.Errorf("task record file: %w", err)
		}
		if !s.policy(rec.Agent).CollectsTasks {
			kept = append(kept, keptRecord{key: rec.Key(), raw: raw})
			continue
		}
		rec.Labels = labels
		records[rec.Key()] = rec
	}
	return records, kept, nil
}

func (s *RecordStore) writeLocked(records map[ports.TaskRecordKey]ports.TaskRecord) error {
	entries := make([]keptRecord, 0, len(records)+len(s.kept))
	for _, rec := range records {
		raw, err := json.Marshal(rec)
		//coverage:exempt a struct of strings, bools and string slices always marshals
		if err != nil {
			return fmt.Errorf("encoding task record file: %w", err)
		}
		entries = append(entries, keptRecord{key: rec.Key(), raw: raw})
	}
	entries = append(entries, s.kept...)
	slices.SortFunc(entries, func(a, b keptRecord) int {
		return cmp.Or(
			strings.Compare(a.key.Host, b.key.Host), strings.Compare(a.key.Agent, b.key.Agent),
			strings.Compare(a.key.SessionID, b.key.SessionID),
		)
	})
	file := recordsFile{Version: recordsFileVersion, Records: make([]json.RawMessage, 0, len(entries))}
	for _, entry := range entries {
		file.Records = append(file.Records, entry.raw)
	}
	data, err := json.Marshal(file)
	//coverage:exempt records already marshaled, and kept ones parsed, always marshal
	if err != nil {
		return fmt.Errorf("encoding task record file: %w", err)
	}
	if err = fileops.AtomicWrite(resolveWriteTarget(s.path), data, recordsFileMode, "task record file"); err != nil {
		return err
	}
	stamp, err := statRecordsFile(s.path)
	//coverage:exempt the file was written a moment ago; only a race with its removal fails here
	if err != nil {
		return err
	}
	s.seen = stamp
	return nil
}

// validateWriteKey checks a key a record is written under: its agent must
// collect tasks.
func (s *RecordStore) validateWriteKey(key ports.TaskRecordKey) error {
	if !validRecordSessionID.MatchString(key.SessionID) {
		return fmt.Errorf("%w: invalid session ID %q", ports.ErrInvalidTaskRecord, key.SessionID)
	}
	status := s.policy(key.Agent)
	if status.CollectsTasks {
		return nil
	}
	if status.Registered {
		return fmt.Errorf("%w: agent %q lists no tasks", ports.ErrInvalidTaskRecord, key.Agent)
	}
	return fmt.Errorf("%w: unknown agent %q", ports.ErrInvalidTaskRecord, key.Agent)
}

// validateStoredRecordKey checks a key read from the file: its agent need
// only have the shape of an ID, since a record may name an agent this build
// does not know. Its session ID is held to the same shape as any other.
func validateStoredRecordKey(key ports.TaskRecordKey) error {
	if !validRecordSessionID.MatchString(key.SessionID) {
		return fmt.Errorf("%w: invalid session ID %q", ports.ErrInvalidTaskRecord, key.SessionID)
	}
	if !ports.ValidAgentID(key.Agent) {
		return fmt.Errorf("%w: invalid agent %q", ports.ErrInvalidTaskRecord, key.Agent)
	}
	return nil
}
