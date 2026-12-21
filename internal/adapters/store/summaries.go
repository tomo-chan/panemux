package store

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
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

// The task summaries' file: each summary's answer, kept on the panemux host
// so a restart does not summarize again. It holds what a card shows and what
// tells whether that answer is still current — the hash of the excerpt it was
// made from and the log version it was last checked against — and never the
// conversation or the excerpt themselves.
//
// The file is a cache: anything it holds can be made again. A file this build
// cannot use is therefore moved aside to <name>.bad-<UTC time>, unchanged,
// and the store starts empty at once. Until a load succeeds nothing is
// written over it.

const (
	summaryStoreFileName = "task-summaries.json"
	// summaryStoreFileMode keeps the file private to the operator, like every
	// other file panemux writes under ~/.config/panemux.
	summaryStoreFileMode os.FileMode = 0600
	// summaryStoreFileVersion is the only format this build reads or writes.
	summaryStoreFileVersion = 1
	// summaryStoreBadSuffix and summaryStoreBadTime name a file moved aside.
	summaryStoreBadSuffix = ".bad-"
	summaryStoreBadTime   = "20060102T150405Z"
	// summaryStoreBadLimit is how many files can be moved aside in one second
	// before another is refused.
	summaryStoreBadLimit = 100
)

var (
	validSummarySessionID = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
	validSummaryInputHash = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// maxStoredSummaryTextBytes and maxStoredSummaryItemBytes are the longest
// text and remaining item a summary can hold: ports.TruncateUTF8 adds its
// mark past the limit.
const (
	maxStoredSummaryTextBytes = ports.MaxSummaryTextBytes + len(ports.TruncationMark)
	maxStoredSummaryItemBytes = ports.MaxSummaryItemBytes + len(ports.TruncationMark)
)

type summaryStoreFile struct {
	Summaries []ports.TaskSummaryEntry `json:"summaries"`
	Version   int                      `json:"version"`
}

type storedSummaryKey struct {
	host      string
	agent     string
	sessionID string
}

func summaryKeyOf(entry ports.TaskSummaryEntry) storedSummaryKey {
	return storedSummaryKey{host: entry.Host, agent: entry.Agent, sessionID: entry.SessionID}
}

// SummaryStore reads and writes the task summaries' file. The owner reads it
// once, when summaries are first used, and from then on writes the summaries
// it holds in memory; an edit made while panemux runs is overwritten by the
// next save.
type SummaryStore struct {
	err  error
	path string
	// attempted is the generation of the last set a save was tried for,
	// whether or not it was written; an older one that arrives later is
	// dropped, so it cannot replace a newer set or clear the newer one's error.
	attempted uint64
	loaded    bool
	mu        sync.Mutex
}

// NewSummaryStore returns a store for the file at path, or for
// DefaultSummaryStorePath when path is "".
func NewSummaryStore(path string) *SummaryStore {
	return &SummaryStore{path: path}
}

// DefaultSummaryStorePath returns ~/.config/panemux/task-summaries.json.
func DefaultSummaryStorePath() (string, error) {
	home, err := homedir.Dir()
	if err != nil {
		return "", fmt.Errorf("getting home directory: %w", err)
	}
	return filepath.Join(home, ".config", "panemux", summaryStoreFileName), nil
}

// Err is why summaries are not being saved: the file could not be loaded, or
// the last save failed. It is nil while they are.
func (s *SummaryStore) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// Load reads the file's summaries. A file it cannot use is moved aside, and
// moved names where to. validate supplies only the source-specific session
// answer; the store applies the format and shared value bounds itself.
func (s *SummaryStore) Load(
	now time.Time, validate ports.SummarySessionValidator,
) (entries []ports.TaskSummaryEntry, moved string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer func() { s.err = err }()
	if s.path == "" {
		if s.path, err = DefaultSummaryStorePath(); err != nil {
			return nil, "", err
		}
	}
	data, err := os.ReadFile(s.path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		s.loaded = true
		return nil, "", nil
	case err != nil:
		return nil, "", fmt.Errorf("reading task summary file: %w", err)
	}
	entries, problem := parseSummaryStoreFile(data, validate)
	if problem != nil {
		if moved, err = moveAside(s.path, s.path+summaryStoreBadSuffix+now.UTC().Format(summaryStoreBadTime)); err != nil {
			return nil, "", fmt.Errorf("moving aside task summary file (%v): %w", problem, err)
		}
		entries = nil
	}
	s.loaded = true
	return entries, moved, nil
}

// moveAside renames path to base, or to base-1, base-2, ... when an earlier
// file moved aside in the same second holds that name, and returns the name
// used. A name it cannot check is tried, and the rename reports why not.
func moveAside(path, base string) (string, error) {
	target := base
	for n := 1; n <= summaryStoreBadLimit; n++ {
		if _, err := os.Lstat(target); err != nil {
			if err := os.Rename(path, target); err != nil {
				return "", fmt.Errorf("renaming to %s: %w", target, err)
			}
			return target, nil
		}
		target = fmt.Sprintf("%s-%d", base, n)
	}
	return "", fmt.Errorf("%d files already moved aside this second", summaryStoreBadLimit)
}

func parseSummaryStoreFile(
	data []byte, validate ports.SummarySessionValidator,
) ([]ports.TaskSummaryEntry, error) {
	var file summaryStoreFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("parsing: %w", err)
	}
	if file.Version != summaryStoreFileVersion {
		return nil, fmt.Errorf("unsupported version %d", file.Version)
	}
	seen := map[storedSummaryKey]bool{}
	for _, entry := range file.Summaries {
		if err := validateStoredSummary(entry, validate); err != nil {
			return nil, err
		}
		if seen[summaryKeyOf(entry)] {
			return nil, fmt.Errorf("duplicate summary for %s session %s", entry.Agent, entry.SessionID)
		}
		seen[summaryKeyOf(entry)] = true
	}
	return file.Summaries, nil
}

// validateStoredSummary checks an entry as the summary owner would have
// written it. Entries whose agent has no source in this build are kept when
// their generic shape is valid; a source-owned session must also be valid for
// that source.
func validateStoredSummary(entry ports.TaskSummaryEntry, validate ports.SummarySessionValidator) error {
	switch {
	case !ports.ValidAgentID(entry.Agent):
		return fmt.Errorf("invalid agent %q", entry.Agent)
	case !validSummarySessionID.MatchString(entry.SessionID) || sourceRejectsSummarySession(entry, validate):
		return fmt.Errorf("invalid session ID %q", entry.SessionID)
	case !validSummaryInputHash.MatchString(entry.InputHash):
		return errors.New("invalid input hash")
	case strings.TrimSpace(entry.Text) == "":
		return errors.New("empty summary")
	case len(entry.Text) > maxStoredSummaryTextBytes || len(entry.Remaining) > ports.MaxSummaryRemaining:
		return errors.New("summary longer than a summary can be")
	case entry.UnexpectedModel != "" && !ports.ValidModelIDString(entry.UnexpectedModel):
		return errors.New("invalid model")
	}
	for _, item := range entry.Remaining {
		switch {
		case strings.TrimSpace(item) == "":
			return errors.New("empty remaining item")
		case len(item) > maxStoredSummaryItemBytes:
			return errors.New("remaining item longer than one can be")
		}
	}
	return nil
}

func sourceRejectsSummarySession(entry ports.TaskSummaryEntry, validate ports.SummarySessionValidator) bool {
	if validate == nil {
		return false
	}
	return validate(entry.Agent, entry.SessionID) == ports.SummarySessionInvalid
}

// Save writes entries as generation gen of the summaries, unless a later
// generation was written already.
func (s *SummaryStore) Save(gen uint64, entries []ports.TaskSummaryEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.loaded {
		return errors.New("task summary file not loaded; not saving over it")
	}
	//mutation:exempt[CONDITIONALS_BOUNDARY] unreachable — each save gets a new, higher generation
	if gen < s.attempted {
		return nil
	}
	s.attempted = gen
	file := summaryStoreFile{Version: summaryStoreFileVersion, Summaries: slices.Clone(entries)}
	if file.Summaries == nil {
		file.Summaries = []ports.TaskSummaryEntry{}
	}
	slices.SortFunc(file.Summaries, func(a, b ports.TaskSummaryEntry) int {
		return cmp.Or(strings.Compare(a.Host, b.Host), strings.Compare(a.Agent, b.Agent),
			strings.Compare(a.SessionID, b.SessionID))
	})
	data, err := json.Marshal(file)
	//coverage:exempt a struct of strings, times and integers always marshals
	if err != nil {
		return fmt.Errorf("encoding task summary file: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		s.err = fmt.Errorf("creating task summary directory: %w", err)
		return s.err
	}
	target := resolveWriteTarget(s.path)
	if err := fileops.AtomicWrite(target, data, summaryStoreFileMode, "task summary file"); err != nil {
		s.err = err
		return err
	}
	s.err = nil
	return nil
}
