package relay

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

const writeHistoryPageSize = 200

// HistoryRow is one destination agmsg row used while recovering an uncertain
// write. IDs remain opaque and equality-only.
type HistoryRow struct {
	ID   string
	Team string
	From string
	To   string
	Body string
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
	return WriteRecord{
		RowID: write.Source.RowID, Team: write.Team, From: write.From, To: write.To, Body: write.Body,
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

// Write accepts exactly one destination write for one source row. Writes for
// one source stream must arrive in order; a different row while an intent is
// unresolved is rejected rather than guessing which write committed.
func (s *Sink) Write(ctx context.Context, write Write) error {
	if err := ValidateWrite(write); err != nil {
		return err
	}
	write.Body = CanonicalBody(write.Body)
	s.mu.Lock()
	defer s.mu.Unlock()
	source := s.sourceLocked(write)
	record := writeRecordOf(write)
	if source.Written != nil && source.Written.RowID == record.RowID {
		if sameWriteRecord(*source.Written, record) {
			return nil
		}
		return fmt.Errorf("%w: source row ID was reused with different content", ErrInvalidWrite)
	}
	if source.Intent != nil {
		if source.Intent.RowID != record.RowID {
			return errors.New("relay write arrived out of order while an earlier write intent is unresolved")
		}
		if !sameWriteRecord(source.Intent.WriteRecord, record) {
			return fmt.Errorf("%w: retry for source row ID carries different content", ErrInvalidWrite)
		}
		return s.finishIntentLocked(ctx, source, source.Intent)
	}
	baseline, err := s.newestMessageIDLocked(ctx, write.Team)
	if err != nil {
		return err
	}
	intent := &WriteIntent{WriteRecord: record, BaselineID: baseline}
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

func (s *Sink) finishIntentLocked(ctx context.Context, source *SourceState, intent *WriteIntent) error {
	written, err := s.verifyIntentWrittenLocked(ctx, intent)
	if err != nil {
		return err
	}
	if !written {
		if err := s.transport.Send(ctx, intent.Team, intent.From, intent.To, intent.Body); err != nil {
			return fmt.Errorf("send relay write through agmsg: %w", err)
		}
	}
	return s.markWrittenLocked(source, intent)
}

func (s *Sink) sendAndMarkWrittenLocked(ctx context.Context, source *SourceState, intent *WriteIntent) error {
	if err := s.transport.Send(ctx, intent.Team, intent.From, intent.To, intent.Body); err != nil {
		return fmt.Errorf("send relay write through agmsg: %w", err)
	}
	return s.markWrittenLocked(source, intent)
}

func (s *Sink) markWrittenLocked(source *SourceState, intent *WriteIntent) error {
	previousIntent := source.Intent
	previousWritten := source.Written
	written := intent.WriteRecord
	source.Written = &written
	source.Intent = nil
	if err := s.saveLocked(); err != nil {
		source.Written = previousWritten
		source.Intent = previousIntent
		return fmt.Errorf("record completed relay write: %w", err)
	}
	return nil
}

// verifyIntentWrittenLocked scans backward from the newest page until the
// baseline recorded before the original send. Exact tuple equality is the only
// evidence agmsg's public schema can provide; it carries no idempotency key.
func (s *Sink) verifyIntentWrittenLocked(ctx context.Context, intent *WriteIntent) (bool, error) {
	beforeID := ""
	for {
		rows, err := s.transport.Messages(ctx, intent.Team, beforeID, writeHistoryPageSize)
		if err != nil {
			return false, fmt.Errorf("read relay write history for verification: %w", err)
		}
		if len(rows) == 0 {
			if intent.BaselineID == "" || beforeID == "" {
				return false, nil
			}
			return false, errors.New("relay write baseline is absent from the destination history")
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
		if len(rows) < writeHistoryPageSize {
			if intent.BaselineID == "" {
				return false, nil
			}
			return false, errors.New("relay write baseline is absent from the destination history")
		}
		next := rows[0].ID
		if next == "" || next == beforeID {
			return false, errors.New("relay write history pagination made no backward progress")
		}
		beforeID = next
	}
}
