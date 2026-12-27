package delivery

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/Coff0xc/sahara/internal/insider"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/privatefile"

	_ "modernc.org/sqlite"
)

var ErrAgentEventConflict = errors.New("agent event ID is already bound to different payload bytes")
var ErrDeadLetterFull = errors.New("agent dead-letter capacity reached")

// AgentOutbox keeps internal-agent observations on the node until the control
// plane accepts them. Permanently rejected records are retained separately for
// operator diagnosis instead of silently disappearing.
type AgentOutbox struct {
	DB              *sql.DB
	Path            string
	Limit           int
	DeadLetterLimit int
	mu              sync.Mutex
	binding         []byte
	reviewKey       []byte
}

func OpenAgentOutbox(ctx context.Context, path string, limit int) (*AgentOutbox, error) {
	if strings.TrimSpace(path) == "" || limit < 10 {
		return nil, errors.New("agent outbox path and capacity are required")
	}
	if err := privatefile.EnsureStateDatabase(path); err != nil {
		return nil, err
	}
	dsn, err := outboxDSN(path)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	value := &AgentOutbox{DB: db, Path: path, Limit: limit, DeadLetterLimit: limit}
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS agent_outbox(
		id TEXT PRIMARY KEY,payload TEXT NOT NULL,created REAL NOT NULL);
		CREATE TABLE IF NOT EXISTS agent_deadletter(
		id TEXT PRIMARY KEY,payload TEXT NOT NULL,reason TEXT NOT NULL,created REAL NOT NULL,failed REAL NOT NULL);
		CREATE TABLE IF NOT EXISTS agent_dispatch(id TEXT PRIMARY KEY,stage TEXT NOT NULL,stamp TEXT NOT NULL);
		CREATE TABLE IF NOT EXISTS agent_hold(id TEXT PRIMARY KEY,reason TEXT NOT NULL,failed REAL NOT NULL);
		CREATE TABLE IF NOT EXISTS agent_review(seq INTEGER PRIMARY KEY AUTOINCREMENT,occurred INTEGER NOT NULL,
			action TEXT NOT NULL,ref TEXT NOT NULL,digest TEXT NOT NULL,marker TEXT NOT NULL,signature TEXT NOT NULL);
		CREATE INDEX IF NOT EXISTS agent_review_identity ON agent_review(marker,action);
		CREATE INDEX IF NOT EXISTS agent_review_ref ON agent_review(ref,action);
		CREATE TRIGGER IF NOT EXISTS agent_dispatch_clear AFTER DELETE ON agent_outbox
			BEGIN DELETE FROM agent_dispatch WHERE id=old.id; DELETE FROM agent_hold WHERE id=old.id; END;`); err != nil {
		db.Close()
		return nil, err
	}
	return value, nil
}

func (value *AgentOutbox) Close() error { return value.DB.Close() }

func (value *AgentOutbox) Put(ctx context.Context, action insider.Action) error {
	if err := action.Validate(time.Now()); err != nil {
		return err
	}
	payload, err := json.Marshal(action)
	if err != nil {
		return err
	}
	value.mu.Lock()
	defer value.mu.Unlock()
	tx, err := value.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var queued, deadletter string
	queuedErr := tx.QueryRowContext(ctx, "SELECT payload FROM agent_outbox WHERE id=?", action.EventID).Scan(&queued)
	deadletterErr := tx.QueryRowContext(ctx, "SELECT payload FROM agent_deadletter WHERE id=?", action.EventID).Scan(&deadletter)
	if queuedErr != nil && !errors.Is(queuedErr, sql.ErrNoRows) {
		return queuedErr
	}
	if deadletterErr != nil && !errors.Is(deadletterErr, sql.ErrNoRows) {
		return deadletterErr
	}
	if queuedErr == nil && queued != string(payload) {
		return ErrAgentEventConflict
	}
	if deadletterErr == nil && deadletter != string(payload) {
		return ErrAgentEventConflict
	}
	if queuedErr == nil || deadletterErr == nil {
		return tx.Commit()
	}
	if len(value.reviewKey) > 0 {
		var retired bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM agent_review WHERE action IN ('retire','requeue') AND marker=?)", value.marker(action.EventID)).Scan(&retired); err != nil {
			return err
		}
		if retired {
			return ErrAgentEventConflict
		}
	}
	var count int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM agent_outbox").Scan(&count); err != nil {
		return err
	}
	if count >= value.Limit {
		return ErrQueueFull
	}
	if err := value.insertAction(ctx, tx, action.EventID, string(payload), model.Epoch(time.Now()), "fresh"); err != nil {
		return err
	}
	return tx.Commit()
}

func (value *AgentOutbox) Batch(ctx context.Context) ([]insider.Action, error) {
	rows, err := value.DB.QueryContext(ctx, "SELECT id,payload FROM agent_outbox ORDER BY created,id LIMIT 50")
	if err != nil {
		return nil, err
	}
	type storedRecord struct {
		id      string
		payload string
	}
	records := make([]storedRecord, 0, 50)
	for rows.Next() {
		var record storedRecord
		if err := rows.Scan(&record.id, &record.payload); err != nil {
			rows.Close()
			return nil, err
		}
		records = append(records, record)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	result := make([]insider.Action, 0, len(records))
	for _, record := range records {
		action, decodeErr := decodeStoredAction(record.payload)
		if decodeErr == nil && action.EventID != record.id {
			decodeErr = errors.New("agent outbox event identity mismatch")
		}
		if decodeErr != nil {
			if err := value.QuarantineStored(ctx, record.id, "stored_payload_invalid"); err != nil {
				return nil, errors.Join(errors.New("quarantine invalid agent outbox record"), err)
			}
			continue
		}
		result = append(result, action)
	}
	return result, nil
}

func decodeStoredAction(payload string) (insider.Action, error) {
	var action insider.Action
	decoder := json.NewDecoder(strings.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&action); err != nil {
		return insider.Action{}, err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return insider.Action{}, errors.New("trailing agent outbox document")
	}
	return action, nil
}

func (value *AgentOutbox) Remove(ctx context.Context, eventID string) error {
	_, err := value.DB.ExecContext(ctx, "DELETE FROM agent_outbox WHERE id=?", eventID)
	return err
}

func (value *AgentOutbox) Reject(ctx context.Context, action insider.Action, reason string) error {
	if strings.TrimSpace(reason) == "" || len(reason) > 128 || strings.ContainsAny(reason, "\x00\r\n\t") {
		return errors.New("invalid dead-letter reason")
	}
	payload, err := json.Marshal(action)
	if err != nil {
		return err
	}
	value.mu.Lock()
	defer value.mu.Unlock()
	tx, err := value.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := model.Epoch(time.Now())
	if err := value.checkDeadLetterCapacity(ctx, tx, action.EventID, string(payload)); err != nil {
		return err
	}
	var existing string
	err = tx.QueryRowContext(ctx, "SELECT payload FROM agent_deadletter WHERE id=?", action.EventID).Scan(&existing)
	if err == nil && existing != string(payload) {
		return ErrAgentEventConflict
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var source string
	var created float64
	err = tx.QueryRowContext(ctx, "SELECT payload,created FROM agent_outbox WHERE id=?", action.EventID).Scan(&source, &created)
	if errors.Is(err, sql.ErrNoRows) {
		if existing == string(payload) {
			return tx.Commit()
		}
		return ErrAgentEventConflict
	}
	if err != nil {
		return err
	}
	if source != string(payload) {
		return ErrAgentEventConflict
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO agent_deadletter(id,payload,reason,created,failed)
		VALUES(?,?,?,?,?)`, action.EventID, string(payload), reason, created, now); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, "DELETE FROM agent_outbox WHERE id=? AND payload=?", action.EventID, string(payload))
	if err != nil {
		return err
	}
	deleted, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if deleted != 1 {
		return ErrAgentEventConflict
	}
	return tx.Commit()
}

func (value *AgentOutbox) checkDeadLetterCapacity(ctx context.Context, tx *sql.Tx, eventID, payload string) error {
	var existing string
	err := tx.QueryRowContext(ctx, "SELECT payload FROM agent_deadletter WHERE id=?", eventID).Scan(&existing)
	if err == nil {
		if existing != payload {
			return ErrAgentEventConflict
		}
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	limit := value.DeadLetterLimit
	if limit < 1 {
		limit = value.Limit
	}
	var count int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM agent_deadletter").Scan(&count); err != nil {
		return err
	}
	if count >= limit {
		return ErrDeadLetterFull
	}
	return nil
}

// QuarantineStored moves the exact stored bytes to the dead-letter table before
// removing the queued row. It preserves the original creation time and never
// overwrites a different dead-letter payload under the same event ID.
func (value *AgentOutbox) QuarantineStored(ctx context.Context, eventID, reason string) error {
	if strings.TrimSpace(reason) == "" || len(reason) > 128 || strings.ContainsAny(reason, "\x00\r\n\t") {
		return errors.New("invalid dead-letter reason")
	}
	value.mu.Lock()
	defer value.mu.Unlock()
	tx, err := value.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var payload string
	var created float64
	if err := tx.QueryRowContext(ctx, "SELECT payload,created FROM agent_outbox WHERE id=?", eventID).Scan(&payload, &created); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	now := model.Epoch(time.Now())
	if err := value.checkDeadLetterCapacity(ctx, tx, eventID, payload); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO agent_deadletter(id,payload,reason,created,failed)
		VALUES(?,?,?,?,?) ON CONFLICT(id) DO NOTHING`, eventID, payload, reason, created, now); err != nil {
		return err
	}
	var retained string
	if err := tx.QueryRowContext(ctx, "SELECT payload FROM agent_deadletter WHERE id=?", eventID).Scan(&retained); err != nil {
		return err
	}
	if retained != payload {
		return ErrAgentEventConflict
	}
	result, err := tx.ExecContext(ctx, "DELETE FROM agent_outbox WHERE id=? AND payload=?", eventID, payload)
	if err != nil {
		return err
	}
	deleted, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if deleted != 1 {
		return ErrAgentEventConflict
	}
	return tx.Commit()
}

func (value *AgentOutbox) Pending(ctx context.Context) (int, error) {
	var count int
	err := value.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM agent_outbox").Scan(&count)
	return count, err
}

func (value *AgentOutbox) DeadLetterCount(ctx context.Context) (int, error) {
	var count int
	err := value.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM agent_deadletter").Scan(&count)
	return count, err
}
