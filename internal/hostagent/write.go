package hostagent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"panemux/internal/agmsgwrite"
	"panemux/internal/fileops"
)

const (
	opWrite       = "write"
	opWriteResult = "write_result"

	maxBoardWriteOpaqueLength = 1024
	boardWritePageSize        = 200
	boardWriteStateMode       = 0600
)

// WriteID identifies one row in the source endpoint's team stream. RowID is
// opaque: agmsg exposes decimal strings in legacy stores and UUIDs in event
// stores, so equality is the only permitted operation.
type WriteID struct {
	SourceEndpoint string `json:"source_endpoint"`
	Team           string `json:"team"`
	RowID          string `json:"row_id"`
}

// WriteRequest is the board write carried by host-agent protocol v3. The
// message fields repeat team because the ID names the source stream position
// while team/from/to/body are the destination write tuple.
type WriteRequest struct {
	ID   WriteID `json:"id"`
	Team string  `json:"team"`
	From string  `json:"from"`
	To   string  `json:"to"`
	Body string  `json:"body"`
}

type boardWriteHistoryRow struct {
	ID   string
	Team string
	From string
	To   string
	Body string
}

type boardWriteExecutor interface {
	Send(ctx context.Context, team, from, to, body string) error
	Messages(ctx context.Context, team, beforeID string, limit int) ([]boardWriteHistoryRow, error)
}

type boardWriteRecord struct {
	RowID string `json:"row_id"`
	Team  string `json:"team"`
	From  string `json:"from"`
	To    string `json:"to"`
	Body  string `json:"body"`
}

type boardWriteIntent struct {
	boardWriteRecord
	BaselineID string `json:"baseline_id"`
}

type boardWriteSourceState struct {
	Written *boardWriteRecord `json:"written,omitempty"`
	Intent  *boardWriteIntent `json:"intent,omitempty"`
}

type boardWriteState struct {
	Sources map[string]map[string]*boardWriteSourceState `json:"sources,omitempty"`
}

func loadBoardWriteState(path string) (boardWriteState, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return boardWriteState{Sources: map[string]map[string]*boardWriteSourceState{}}, nil
		}
		return boardWriteState{}, fmt.Errorf("read board write state: %w", err)
	}
	var state boardWriteState
	if err := json.Unmarshal(data, &state); err != nil {
		return boardWriteState{}, fmt.Errorf("parse board write state: %w", err)
	}
	if state.Sources == nil {
		state.Sources = map[string]map[string]*boardWriteSourceState{}
	}
	for _, byTeam := range state.Sources {
		for _, source := range byTeam {
			if source == nil {
				continue
			}
			if source.Written != nil {
				source.Written.Body = agmsgwrite.CanonicalMessageBody(source.Written.Body)
			}
			if source.Intent != nil {
				source.Intent.Body = agmsgwrite.CanonicalMessageBody(source.Intent.Body)
			}
		}
	}
	return state, nil
}

type boardWriteStore struct {
	executor boardWriteExecutor
	state    boardWriteState
	path     string
	mu       sync.Mutex
}

func newBoardWriteStore(path string, executor boardWriteExecutor) (*boardWriteStore, error) {
	state, err := loadBoardWriteState(path)
	if err != nil {
		return nil, err
	}
	return &boardWriteStore{path: path, executor: executor, state: state}, nil
}

func validateOpaqueWriteValue(label, value string) error {
	if value == "" {
		return fmt.Errorf("board write %s is empty", label)
	}
	if len(value) > maxBoardWriteOpaqueLength {
		return fmt.Errorf("board write %s exceeds %d bytes", label, maxBoardWriteOpaqueLength)
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return fmt.Errorf("board write %s contains a control character", label)
		}
	}
	return nil
}

func validateBoardWrite(write WriteRequest) error {
	if err := validateOpaqueWriteValue("source endpoint", write.ID.SourceEndpoint); err != nil {
		return err
	}
	if err := validateOpaqueWriteValue("row id", write.ID.RowID); err != nil {
		return err
	}
	if write.ID.Team != write.Team {
		return fmt.Errorf("board write id team %q does not match write team %q", write.ID.Team, write.Team)
	}
	if err := agmsgwrite.ValidateIdentifiers(write.Team, write.From, write.To); err != nil {
		return err //nolint:wrapcheck // transparent shared validation contract
	}
	return agmsgwrite.ValidateMessageBody(write.Body) //nolint:wrapcheck // transparent shared validation contract
}

func writeRecordOf(write WriteRequest) boardWriteRecord {
	return boardWriteRecord{
		RowID: write.ID.RowID, Team: write.Team, From: write.From, To: write.To, Body: write.Body,
	}
}

func sameBoardWriteRecord(a boardWriteRecord, b boardWriteRecord) bool {
	return a == b
}

func (s *boardWriteStore) sourceLocked(write WriteRequest) *boardWriteSourceState {
	byTeam := s.state.Sources[write.ID.SourceEndpoint]
	if byTeam == nil {
		byTeam = map[string]*boardWriteSourceState{}
		s.state.Sources[write.ID.SourceEndpoint] = byTeam
	}
	source := byTeam[write.ID.Team]
	if source == nil {
		source = &boardWriteSourceState{}
		byTeam[write.ID.Team] = source
	}
	return source
}

func (s *boardWriteStore) saveLocked() error {
	data, err := json.Marshal(s.state)
	//coverage:exempt json.Marshal cannot fail for this state tree of strings, booleans, and nested maps
	if err != nil {
		return fmt.Errorf("encode board write state: %w", err)
	}
	return fileops.AtomicWrite(s.path, data, boardWriteStateMode, "board write state")
}

// Write serializes every board write in this agent. The relay sends one row
// at a time for a source endpoint/team and persists its receive position
// before starting the next row, so the durable dedupe record is exactly the
// newest written row plus at most one unresolved intent — not a fixed-size
// history window.
func (s *boardWriteStore) Write(ctx context.Context, write WriteRequest) error {
	if err := validateBoardWrite(write); err != nil {
		return err
	}
	write.Body = agmsgwrite.CanonicalMessageBody(write.Body)
	s.mu.Lock()
	defer s.mu.Unlock()
	source := s.sourceLocked(write)
	record := writeRecordOf(write)
	if source.Written != nil && sameBoardWriteRecord(*source.Written, record) {
		return nil
	}
	if source.Intent != nil {
		if !sameBoardWriteRecord(source.Intent.boardWriteRecord, record) {
			return errors.New("board write arrived out of order while an earlier write intent is unresolved")
		}
		return s.finishIntentLocked(ctx, source, source.Intent)
	}
	baseline, err := s.newestMessageIDLocked(ctx, write.Team)
	if err != nil {
		return err
	}
	intent := &boardWriteIntent{boardWriteRecord: record, BaselineID: baseline}
	source.Intent = intent
	if err := s.saveLocked(); err != nil {
		source.Intent = nil
		return fmt.Errorf("record board write intent: %w", err)
	}
	return s.sendAndMarkWrittenLocked(ctx, source, intent)
}

func (s *boardWriteStore) newestMessageIDLocked(ctx context.Context, team string) (string, error) {
	rows, err := s.executor.Messages(ctx, team, "", 1)
	if err != nil {
		return "", fmt.Errorf("read board write baseline: %w", err)
	}
	if len(rows) == 0 {
		return "", nil
	}
	return rows[len(rows)-1].ID, nil
}

func (s *boardWriteStore) finishIntentLocked(
	ctx context.Context, source *boardWriteSourceState, intent *boardWriteIntent,
) error {
	written, err := s.verifyIntentWrittenLocked(ctx, intent)
	if err != nil {
		return err
	}
	if !written {
		if err := s.executor.Send(ctx, intent.Team, intent.From, intent.To, intent.Body); err != nil {
			return fmt.Errorf("send board write through agmsg: %w", err)
		}
	}
	return s.markWrittenLocked(source, intent)
}

func (s *boardWriteStore) sendAndMarkWrittenLocked(
	ctx context.Context, source *boardWriteSourceState, intent *boardWriteIntent,
) error {
	if err := s.executor.Send(ctx, intent.Team, intent.From, intent.To, intent.Body); err != nil {
		return fmt.Errorf("send board write through agmsg: %w", err)
	}
	return s.markWrittenLocked(source, intent)
}

func (s *boardWriteStore) markWrittenLocked(source *boardWriteSourceState, intent *boardWriteIntent) error {
	previousIntent := source.Intent
	previousWritten := source.Written
	written := intent.boardWriteRecord
	source.Written = &written
	source.Intent = nil
	if err := s.saveLocked(); err != nil {
		source.Written = previousWritten
		source.Intent = previousIntent
		return fmt.Errorf("record completed board write: %w", err)
	}
	return nil
}

// verifyIntentWrittenLocked scans backward from the newest page until the
// baseline recorded before the original send. Exact tuple equality is the only
// evidence agmsg's public schema can provide; it carries no idempotency key.
func (s *boardWriteStore) verifyIntentWrittenLocked(ctx context.Context, intent *boardWriteIntent) (bool, error) {
	beforeID := ""
	for {
		rows, err := s.executor.Messages(ctx, intent.Team, beforeID, boardWritePageSize)
		if err != nil {
			return false, fmt.Errorf("read board write history for verification: %w", err)
		}
		if len(rows) == 0 {
			if intent.BaselineID == "" || beforeID == "" {
				return false, nil
			}
			return false, errors.New("board write baseline is absent from the destination history")
		}
		for i := len(rows) - 1; i >= 0; i-- {
			row := rows[i]
			if intent.BaselineID != "" && row.ID == intent.BaselineID {
				return false, nil
			}
			if row.Team == intent.Team && row.From == intent.From && row.To == intent.To && row.Body == intent.Body {
				return true, nil
			}
		}
		if len(rows) < boardWritePageSize {
			if intent.BaselineID == "" {
				return false, nil
			}
			return false, errors.New("board write baseline is absent from the destination history")
		}
		next := rows[0].ID
		if next == "" || next == beforeID {
			return false, errors.New("board write history pagination made no backward progress")
		}
		beforeID = next
	}
}

// localBoardWriteExecutor executes the operator-installed agmsg copy on the
// host where this agent resides. The shell executable is a hardcoded system
// literal; team/from/to are validated positional parameters and the body is
// stdin data, never script text or an option-bearing argument.
type localBoardWriteExecutor struct {
	home func() (string, error)
}

const localBoardSendScript = agmsgwrite.Environment +
	`exec "$HOME/.agents/skills/agmsg/scripts/send.sh" "$1" "$2" "$3" --body - --force`
const localBoardMessagesScript = agmsgwrite.Environment + `if [ -n "$3" ]; then
  exec "$HOME/.agents/skills/agmsg/scripts/api.sh" get teams "$1" messages --limit "$2" --before-id "$3"
else
  exec "$HOME/.agents/skills/agmsg/scripts/api.sh" get teams "$1" messages --limit "$2"
fi`

func (e localBoardWriteExecutor) Send(ctx context.Context, team, from, to, body string) error {
	if err := agmsgwrite.ValidateIdentifiers(team, from, to); err != nil {
		return err //nolint:wrapcheck // transparent shared validation contract
	}
	if err := agmsgwrite.ValidateMessageBody(body); err != nil {
		return err //nolint:wrapcheck // transparent shared validation contract
	}
	home, err := e.home()
	if err != nil {
		return err
	}
	//nolint:gosec,lll // literal shell plus validated positional data; body stays on stdin
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", localBoardSendScript, "panemux-agent-write",
		team, from, to)
	cmd.Env = append(os.Environ(), "HOME="+home)
	cmd.Stdin = strings.NewReader(body)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("agmsg send.sh (agent): %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func (e localBoardWriteExecutor) Messages(
	ctx context.Context, team, beforeID string, limit int,
) ([]boardWriteHistoryRow, error) {
	if err := agmsgwrite.ValidateIdentifier("team", team); err != nil {
		return nil, err //nolint:wrapcheck // transparent shared validation contract
	}
	home, err := e.home()
	if err != nil {
		return nil, err
	}
	//nolint:gosec,lll // literal shell plus validated positional data
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", localBoardMessagesScript, "panemux-agent-read",
		team, strconv.Itoa(limit), beforeID)
	cmd.Env = append(os.Environ(), "HOME="+home)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("agmsg api.sh messages (agent): %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return parseBoardWriteHistoryRows(out), nil
}

type boardWriteHistoryWireRow struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	Team string `json:"team"`
	From string `json:"from"`
	To   string `json:"to"`
	Body string `json:"body"`
}

func parseBoardWriteHistoryRows(data []byte) []boardWriteHistoryRow {
	var rows []boardWriteHistoryRow
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var raw boardWriteHistoryWireRow
		if err := json.Unmarshal(line, &raw); err != nil || raw.Type != "message_sent" {
			continue
		}
		rows = append(rows, boardWriteHistoryRow{ID: raw.ID, Team: raw.Team, From: raw.From, To: raw.To, Body: raw.Body})
	}
	return rows
}

// defaultBoardWriteHandler constructs the production write store lazily so a
// corrupt write-side state file does not prevent observation-only startup.
type defaultBoardWriteHandler struct {
	statePath func() (string, error)
	home      func() (string, error)
	store     *boardWriteStore
	err       error
	mu        sync.Mutex
}

func newDefaultBoardWriteHandler(statePath, home func() (string, error)) *defaultBoardWriteHandler {
	return &defaultBoardWriteHandler{statePath: statePath, home: home}
}

func (h *defaultBoardWriteHandler) Write(ctx context.Context, write WriteRequest) error {
	h.mu.Lock()
	if h.store == nil && h.err == nil {
		var path string
		path, h.err = h.statePath()
		if h.err == nil {
			h.store, h.err = newBoardWriteStore(path, localBoardWriteExecutor{home: h.home})
		}
	}
	store, err := h.store, h.err
	h.mu.Unlock()
	if err != nil {
		return err
	}
	return store.Write(ctx, write)
}
