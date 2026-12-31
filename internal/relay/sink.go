package relay

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"
)

const writeHistoryPageSize = 200

// HistoryRow is one destination agmsg row used while recovering an uncertain
// write. IDs remain opaque and equality-only.
type HistoryRow struct {
	At   time.Time
	ID   string
	Team string
	From string
	To   string
	Body string
	// BodyOversized means the Publisher omitted Body because the source row
	// exceeded MaxBodyBytes. It is relay transport metadata, not agmsg content.
	BodyOversized bool
}

// Writer is the local agmsg write port used by Sink.
type Writer interface {
	Send(ctx context.Context, team, from, to, body string) error
}

// HistoryReader pages destination agmsg rows backward. Messages returns the
// newest rows before beforeID in source order; an empty beforeID starts at the
// newest page.
type HistoryReader interface {
	Messages(ctx context.Context, team, beforeID string, limit int) ([]HistoryRow, error)
}

// Transport combines the local agmsg ports Sink needs.
type Transport interface {
	Writer
	HistoryReader
}

// Sink is the idempotent consumer for relay writes on one host. It records an
// intent before invoking agmsg and records completion after it, so a retry
// after an uncertain result can verify history instead of writing a duplicate.
type Sink struct {
	transport Transport
	log       WriteLog
	state     WriteLogState
	mu        sync.Mutex
}

// NewSink loads durable state and returns a Sink over transport.
func NewSink(transport Transport, log WriteLog) (*Sink, error) {
	state, err := log.Load()
	if err != nil {
		return nil, fmt.Errorf("load write log: %w", err)
	}
	return &Sink{transport: transport, log: log, state: state}, nil
}

// NewFileSink returns a Sink whose state is one private atomic JSON file.
func NewFileSink(path string, transport Transport) (*Sink, error) {
	return NewSink(transport, FileWriteLog{Path: path})
}

// LazySink defers state loading until the first write so a corrupt write log
// does not prevent an otherwise useful agent from starting its read-only
// observation service. Construction errors are cached: retrying every message
// would repeat the same expensive failure and hide the original shape.
type LazySink struct {
	newSink func() (*Sink, error)
	sink    *Sink
	err     error
	mu      sync.Mutex
}

func NewLazySink(newSink func() (*Sink, error)) *LazySink {
	return &LazySink{newSink: newSink}
}

func (l *LazySink) Write(ctx context.Context, write Write) error {
	l.mu.Lock()
	if l.sink == nil && l.err == nil {
		l.sink, l.err = l.newSink()
	}
	sink, err := l.sink, l.err
	l.mu.Unlock()
	if err != nil {
		return err
	}
	return sink.Write(ctx, write) //nolint:wrapcheck // transparent lazy composition seam
}

func writeRecordOf(write Write) WriteRecord {
	bodySum := sha256.Sum256([]byte(write.Body))
	return WriteRecord{
		RowID: write.Source.RowID, Team: write.Team, From: write.From, To: write.To,
		BodySHA256: hex.EncodeToString(bodySum[:]), BodyLength: len(write.Body),
	}
}

func sameWriteRecord(a, b WriteRecord) bool {
	return a == b
}

func (s *Sink) sourceLocked(write Write) *SourceState {
	byTeam := s.state.Sources[write.Source.Host]
	if byTeam == nil {
		byTeam = map[string]*SourceState{}
		s.state.Sources[write.Source.Host] = byTeam
	}
	source := byTeam[write.Source.Team]
	if source == nil {
		source = &SourceState{}
		byTeam[write.Source.Team] = source
	}
	return source
}

func (s *Sink) saveLocked() error {
	return s.log.Save(s.state) //nolint:wrapcheck // transparent state adapter
}

func writtenRecordExists(source *SourceState, record WriteRecord) bool {
	for _, written := range source.Written {
		if written.RowID == record.RowID && sameWriteRecord(written, record) {
			return true
		}
	}
	return false
}

func certainlyNotStored(err error) bool {
	return errors.Is(err, ErrWriteNotStored) || errors.Is(err, ErrInvalidWrite)
}

// Write accepts exactly one destination write for one source row. A completed
// record deduplicates only the identical source row and destination tuple: a
// different payload under the same opaque ID is outside the sink's host-identity
// responsibility and is not suppressed as a duplicate. A different row first
// settles any earlier unresolved intent: certain non-storage abandons it, while
// an uncertain outcome is proved against destination history or retried. The
// next row is accepted only after that settlement.
func (s *Sink) Write(ctx context.Context, write Write) error {
	if err := ValidateWrite(write); err != nil {
		return err
	}
	write.Body = CanonicalBody(write.Body)
	s.mu.Lock()
	defer s.mu.Unlock()
	source := s.sourceLocked(write)
	record := writeRecordOf(write)
	if writtenRecordExists(source, record) {
		return nil
	}
	if source.Intent != nil {
		intent := source.Intent
		if intent.RowID == record.RowID {
			if !sameWriteRecord(intent.WriteRecord, record) {
				return fmt.Errorf("%w: retry for source row ID carries different content", ErrInvalidWrite)
			}
			_, err := s.finishIntentLocked(ctx, source, intent)
			return err
		}
		settled, err := s.finishIntentLocked(ctx, source, intent)
		if err != nil && !settled {
			return fmt.Errorf("resolve earlier relay write intent: %w", err)
		}
	}
	baseline, err := s.newestMessageIDLocked(ctx, write.Team)
	if err != nil {
		return err
	}
	intent := &WriteIntent{WriteRecord: record, Body: write.Body, BaselineID: baseline}
	source.Intent = intent
	if err := s.saveLocked(); err != nil {
		source.Intent = nil
		return fmt.Errorf("record relay write intent: %w", err)
	}
	return s.sendAndMarkWrittenLocked(ctx, source, intent)
}

func (s *Sink) newestMessageIDLocked(ctx context.Context, team string) (string, error) {
	rows, err := s.transport.Messages(ctx, team, "", 1)
	if err != nil {
		return "", fmt.Errorf("read relay write baseline: %w", err)
	}
	if len(rows) == 0 {
		return "", nil
	}
	return rows[len(rows)-1].ID, nil
}

// finishIntentLocked settles one unresolved intent. The boolean reports that
// the intent no longer blocks later rows: either completion was recorded, or a
// certainly unstored attempt was abandoned. An error can accompany the true
// result so a direct retry still learns why its row did not complete.
func (s *Sink) finishIntentLocked(ctx context.Context, source *SourceState, intent *WriteIntent) (bool, error) {
	written, err := s.verifyIntentWrittenLocked(ctx, intent)
	if err != nil {
		return false, err
	}
	if !written {
		if err := s.transport.Send(ctx, intent.Team, intent.From, intent.To, intent.Body); err != nil {
			wrapped := fmt.Errorf("send relay write through agmsg: %w", err)
			if !certainlyNotStored(err) {
				return false, wrapped
			}
			if abandonErr := s.abandonIntentLocked(source); abandonErr != nil {
				return false, fmt.Errorf("%w; abandoning the certainly unstored intent also failed: %w", wrapped, abandonErr)
			}
			return true, wrapped
		}
	}
	if err := s.markWrittenLocked(source, intent); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Sink) sendAndMarkWrittenLocked(ctx context.Context, source *SourceState, intent *WriteIntent) error {
	if err := s.transport.Send(ctx, intent.Team, intent.From, intent.To, intent.Body); err != nil {
		wrapped := fmt.Errorf("send relay write through agmsg: %w", err)
		if certainlyNotStored(err) {
			if abandonErr := s.abandonIntentLocked(source); abandonErr != nil {
				return fmt.Errorf("%w; abandoning the certainly unstored intent also failed: %w", wrapped, abandonErr)
			}
		}
		return wrapped
	}
	return s.markWrittenLocked(source, intent)
}

func (s *Sink) abandonIntentLocked(source *SourceState) error {
	previousIntent := source.Intent
	source.Intent = nil
	if err := s.saveLocked(); err != nil {
		source.Intent = previousIntent
		return fmt.Errorf("abandon certainly unstored relay write intent: %w", err)
	}
	return nil
}

func (s *Sink) markWrittenLocked(source *SourceState, intent *WriteIntent) error {
	previousIntent := source.Intent
	previousWritten := append([]WriteRecord(nil), source.Written...)
	source.Written = append(source.Written, intent.WriteRecord)
	//mutation:exempt[CONDITIONALS_BOUNDARY] EQUIVALENT: slicing at the limit is the identity
	if len(source.Written) > writtenRecordLimit {
		source.Written = append([]WriteRecord(nil), source.Written[len(source.Written)-writtenRecordLimit:]...)
	}
	source.Intent = nil
	if err := s.saveLocked(); err != nil {
		source.Written = previousWritten
		source.Intent = previousIntent
		return fmt.Errorf("record completed relay write: %w", err)
	}
	return nil
}

// verifyIntentWrittenLocked scans backward from the newest page until the
// baseline recorded before the original send. Exact tuple equality is evidence
// only when the baseline orders it after the send attempt; agmsg carries no
// idempotency key. If the baseline itself is no longer visible at the end of
// history, the write remains unproven and the caller retries it, preferring a
// possible duplicate over silent loss.
func (s *Sink) verifyIntentWrittenLocked(ctx context.Context, intent *WriteIntent) (bool, error) {
	beforeID := ""
	exactTupleSeen := false
	for {
		rows, err := s.transport.Messages(ctx, intent.Team, beforeID, writeHistoryPageSize)
		if err != nil {
			return false, fmt.Errorf("read relay write history for verification: %w", err)
		}
		if len(rows) == 0 {
			return false, nil
		}
		baselineFound := false
		for i := len(rows) - 1; i >= 0; i-- {
			row := rows[i]
			if intent.BaselineID != "" && row.ID == intent.BaselineID {
				baselineFound = true
				break
			}
			if row.Team == intent.Team && row.From == intent.From && row.To == intent.To && row.Body == intent.Body {
				if intent.BaselineID == "" {
					return true, nil
				}
				exactTupleSeen = true
			}
		}
		if baselineFound {
			return exactTupleSeen, nil
		}
		if len(rows) < writeHistoryPageSize {
			return false, nil
		}
		next := rows[0].ID
		if next == "" || next == beforeID {
			return false, errors.New("relay write history pagination made no backward progress")
		}
		beforeID = next
	}
}
