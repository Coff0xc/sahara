package delivery

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	archivepkg "github.com/Coff0xc/sahara/internal/archive"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/swarm"
	"github.com/google/uuid"

	_ "modernc.org/sqlite"
)

var ErrQueueConflict = ErrObservationConflict
var ErrQueueFull = errors.New("durable queue capacity reached")
var ErrObservationConflict = errors.New("queued observation content differs for this event ID")
var ErrArchiveSourceChanged = errors.New("outbox source changed after archive snapshot")
var ErrArchiveConflict = errors.New("archive row conflicts with existing outbox record")
var ErrArchiveCapacity = errors.New("archive restore exceeds outbox lane capacity")

type Lane string

const (
	OrdinaryLane  Lane = "ordinary"
	LifecycleLane Lane = "lifecycle"
)

type RecoveryStats struct {
	TrackedSince                float64 `json:"tracked_since"`
	CapacityRefusals            uint64  `json:"capacity_refusals"`
	LiveResponseUnavailable     uint64  `json:"live_response_unavailable"`
	LastLiveResponseUnavailable float64 `json:"last_live_response_unavailable"`
}

type QueueStats struct {
	Recovery           RecoveryStats      `json:"recovery"`
	Ordinary           int                `json:"ordinary"`
	Lifecycle          int                `json:"lifecycle"`
	Deferred           int                `json:"deferred"`
	RetryAttempts      int                `json:"retry_attempts"`
	DeferredByStatus   map[int]int        `json:"deferred_by_status"`
	CapacityPerLane    int                `json:"capacity_per_lane"`
	OrdinaryRemaining  int                `json:"ordinary_remaining"`
	LifecycleRemaining int                `json:"lifecycle_remaining"`
	LaneRetries        map[Lane]LaneRetry `json:"lane_retries"`
}

type LaneRetry struct {
	RetryAt  float64 `json:"retry_at"`
	Status   int     `json:"status"`
	Attempts int     `json:"attempts"`
}

// StoredRecordError identifies a retained record without exposing its payload.
type StoredRecordError struct {
	ID  string
	Err error
}

func (value *StoredRecordError) Error() string { return "invalid stored observation" }
func (value *StoredRecordError) Unwrap() error { return value.Err }

type Outbox struct {
	DB        *sql.DB
	Path      string
	Limit     int
	mu        sync.Mutex
	refused   atomic.Uint64
	readOwner string
}

func OpenOutbox(ctx context.Context, path string, limit int) (*Outbox, error) {
	if strings.TrimSpace(path) == "" || limit < 10 {
		return nil, errors.New("outbox path and capacity are required")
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
	value := &Outbox{DB: db, Path: path, Limit: limit, readOwner: uuid.NewString()}
	if _, err := db.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS outbox(id TEXT PRIMARY KEY,payload TEXT NOT NULL,created REAL NOT NULL)"); err != nil {
		db.Close()
		return nil, err
	}
	if err := value.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return value, nil
}

func (value *Outbox) Close() error { return value.DB.Close() }

func (value *Outbox) migrate(ctx context.Context) error {
	tx, err := value.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, "PRAGMA table_info(outbox)")
	if err != nil {
		return err
	}
	columns := map[string]bool{}
	for rows.Next() {
		var index, required, primary int
		var name, kind string
		var defaultValue sql.NullString
		if err := rows.Scan(&index, &name, &kind, &required, &defaultValue, &primary); err != nil {
			rows.Close()
			return err
		}
		columns[name] = true
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, column := range []struct{ name, definition string }{
		{"lane", "TEXT NOT NULL DEFAULT 'ordinary'"},
		{"available_at", "REAL NOT NULL DEFAULT 0"},
		{"attempts", "INTEGER NOT NULL DEFAULT 0"},
		{"last_status", "INTEGER NOT NULL DEFAULT 0"},
		{"blocks_lane", "INTEGER NOT NULL DEFAULT 0"},
	} {
		if !columns[column.name] {
			if _, err := tx.ExecContext(ctx, "ALTER TABLE outbox ADD COLUMN "+column.name+" "+column.definition); err != nil {
				return err
			}
		}
	}
	// Older binaries keep inserting the original columns. Reclassify their
	// lifecycle records without changing the original bytes or retry identity.
	rows, err = tx.QueryContext(ctx, "SELECT id,payload FROM outbox WHERE lane=?", OrdinaryLane)
	if err != nil {
		return err
	}
	var lifecycleIDs []string
	for rows.Next() {
		var id, payload string
		if err := rows.Scan(&id, &payload); err != nil {
			rows.Close()
			return err
		}
		var envelope struct {
			Lifecycle *json.RawMessage `json:"lifecycle"`
		}
		if err := json.Unmarshal([]byte(payload), &envelope); err == nil && envelope.Lifecycle != nil {
			lifecycleIDs = append(lifecycleIDs, id)
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, id := range lifecycleIDs {
		if _, err := tx.ExecContext(ctx, "UPDATE outbox SET lane=? WHERE id=?", LifecycleLane, id); err != nil {
			return err
		}
	}
	// Counting a lane on every admission scans the entire backlog. Keep
	// depth in the same transaction as the row, including operations by
	// older binaries, and reconcile both counters during migration.
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS outbox_depth(
 lane TEXT PRIMARY KEY, depth INTEGER NOT NULL CHECK(depth>=0));
 DELETE FROM outbox_depth;
 INSERT INTO outbox_depth VALUES
 ('ordinary',(SELECT COUNT(*) FROM outbox WHERE lane='ordinary')),
 ('lifecycle',(SELECT COUNT(*) FROM outbox WHERE lane='lifecycle'));
 CREATE TRIGGER IF NOT EXISTS outbox_depth_insert AFTER INSERT ON outbox BEGIN
 UPDATE outbox_depth SET depth=depth+1 WHERE lane=NEW.lane; END;
 CREATE TRIGGER IF NOT EXISTS outbox_depth_delete AFTER DELETE ON outbox BEGIN
 UPDATE outbox_depth SET depth=depth-1 WHERE lane=OLD.lane; END;
 CREATE TRIGGER IF NOT EXISTS outbox_depth_move AFTER UPDATE OF lane ON outbox WHEN OLD.lane<>NEW.lane BEGIN
 UPDATE outbox_depth SET depth=depth-1 WHERE lane=OLD.lane;
 UPDATE outbox_depth SET depth=depth+1 WHERE lane=NEW.lane; END;`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "CREATE INDEX IF NOT EXISTS outbox_lane_order ON outbox(lane,created,id)"); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "CREATE INDEX IF NOT EXISTS outbox_lane_retry ON outbox(lane,blocks_lane,available_at)"); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
 CREATE TABLE IF NOT EXISTS outbox_recovery(
  id INTEGER PRIMARY KEY CHECK(id=1), tracked_since REAL NOT NULL, capacity_refusals INTEGER NOT NULL DEFAULT 0,
  live_response_unavailable INTEGER NOT NULL DEFAULT 0, last_live_response_unavailable REAL NOT NULL DEFAULT 0);
 INSERT OR IGNORE INTO outbox_recovery(id,tracked_since) VALUES(1,?);`, model.Epoch(time.Now())); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, readOutboxSchema); err != nil {
		return err
	}
	return tx.Commit()
}

func (value *Outbox) Put(ctx context.Context, observation model.Observation) error {
	return value.put(ctx, observation, nil)
}

func (value *Outbox) put(ctx context.Context, observation model.Observation, read *swarm.ReadBatch) error {
	if err := observation.Validate(); err != nil {
		return err
	}
	payload, err := json.Marshal(observation)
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
	id := observation.EventID.String()
	var retained string
	err = tx.QueryRowContext(ctx, "SELECT payload FROM outbox WHERE id=?", id).Scan(&retained)
	switch {
	case err == nil:
		if read != nil {
			// A second live HTTP writer must never own an existing event.
			return ErrObservationConflict
		}
		if retained == string(payload) {
			return nil
		}
		// Legacy Python nodes may have written the same document with a
		// different property order or indentation.
		old, err := decodeObservation(retained)
		if err != nil {
			return &StoredRecordError{ID: id, Err: err}
		}
		normalized, err := json.Marshal(old)
		if err != nil {
			return err
		}
		if string(normalized) != string(payload) {
			return ErrObservationConflict
		}
		return nil
	case !errors.Is(err, sql.ErrNoRows):
		return err
	}
	lane := OrdinaryLane
	if observation.Lifecycle != nil {
		lane = LifecycleLane
	}
	var count int
	if err := tx.QueryRowContext(ctx, "SELECT depth FROM outbox_depth WHERE lane=?", lane).Scan(&count); err != nil {
		return err
	}
	if read != nil && count < value.Limit {
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM swarm_read_outbox").Scan(&count); err != nil {
			return err
		}
	}
	if count >= value.Limit {
		value.refused.Add(1)
		if _, err := tx.ExecContext(ctx, "UPDATE outbox_recovery SET capacity_refusals=capacity_refusals+1 WHERE id=1"); err != nil {
			return errors.Join(ErrQueueFull, err)
		}
		if err := tx.Commit(); err != nil {
			return errors.Join(ErrQueueFull, err)
		}
		return ErrQueueFull
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO outbox(id,payload,created,lane) VALUES(?,?,?,?)",
		id, string(payload), model.Epoch(time.Now()), lane); err != nil {
		return err
	}
	if read != nil {
		payload, err := json.Marshal(read.Outcomes[0])
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO swarm_read_outbox(id,sensor_id,generation,owner,payload) VALUES(?,?,?,?,?)",
			id, read.SensorID, read.Generation, value.readOwner, string(payload)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// PutVerified retains the live-ingest API. All deliveries now validate retries.
func (value *Outbox) PutVerified(ctx context.Context, observation model.Observation) error {
	return value.Put(ctx, observation)
}

func (value *Outbox) Remove(ctx context.Context, eventID string) error {
	_, err := value.DB.ExecContext(ctx, "DELETE FROM outbox WHERE id=?", eventID)
	return err
}

// Archive snapshots every queued row into encrypted segments. It never
// removes source rows; callers must run PruneArchive only after Verify has
// authenticated the archive and confirmed each source payload is unchanged.
func (value *Outbox) Archive(ctx context.Context, destination, checkpointPath, key string, segmentBytes int) (archivepkg.Manifest, error) {
	dsn, err := outboxReadDSN(value.Path)
	if err != nil {
		return archivepkg.Manifest{}, err
	}
	reader, err := sql.Open("sqlite", dsn)
	if err != nil {
		return archivepkg.Manifest{}, err
	}
	defer reader.Close()
	reader.SetMaxOpenConns(1)
	tx, err := reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return archivepkg.Manifest{}, err
	}
	rows, err := tx.QueryContext(ctx, "SELECT id,payload,created FROM outbox ORDER BY created,id")
	if err != nil {
		_ = tx.Rollback()
		return archivepkg.Manifest{}, err
	}
	next := func() (archivepkg.Record, bool, error) {
		if !rows.Next() {
			return archivepkg.Record{}, false, rows.Err()
		}
		var id, payload string
		var created float64
		if err := rows.Scan(&id, &payload, &created); err != nil {
			return archivepkg.Record{}, false, err
		}
		return archivepkg.Record{ID: id, CreatedAt: time.Unix(int64(created), int64((created-float64(int64(created)))*1e9)).UTC(), Payload: []byte(payload)}, true, nil
	}
	manifest, archiveErr := archivepkg.CreateFrom(destination, key, next, archivepkg.Options{SegmentBytes: segmentBytes, CheckpointPath: checkpointPath})
	rowsErr := rows.Close()
	txErr := tx.Rollback()
	if errors.Is(txErr, sql.ErrTxDone) {
		txErr = nil
	}
	if err := errors.Join(archiveErr, rowsErr, txErr); err != nil {
		return archivepkg.Manifest{}, err
	}
	return manifest, nil
}

// PruneArchive verifies the encrypted archive and deletes only rows whose ID
// and exact payload still match the archived snapshot. Any mismatch aborts the
// transaction, leaving every source row intact.
func (value *Outbox) PruneArchive(ctx context.Context, destination, checkpointPath, key string) (int, error) {
	value.mu.Lock()
	defer value.mu.Unlock()
	tx, err := value.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	removed := 0
	_, err = archivepkg.VerifyEach(destination, key, checkpointPath, func(record archivepkg.Record) error {
		result, err := tx.ExecContext(ctx, "DELETE FROM outbox WHERE id=? AND payload=? AND created=?", record.ID, string(record.Payload), model.Epoch(record.CreatedAt))
		if err != nil {
			return err
		}
		changed, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if changed != 1 {
			return ErrArchiveSourceChanged
		}
		removed++
		return nil
	})
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return removed, nil
}

// RestoreArchive streams archive verification and inserts into one write
// transaction. Each record is inserted only when its event ID, exact payload
// and derived lane match; integrity, capacity or conflict errors roll back all
// rows so partial recovery is never reported as success.
func (value *Outbox) RestoreArchive(ctx context.Context, destination, checkpointPath, key string) (int, error) {
	value.mu.Lock()
	defer value.mu.Unlock()
	tx, err := value.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var ordinaryCount, lifecycleCount int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM outbox WHERE lane=?", OrdinaryLane).Scan(&ordinaryCount); err != nil {
		return 0, err
	}
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM outbox WHERE lane=?", LifecycleLane).Scan(&lifecycleCount); err != nil {
		return 0, err
	}
	newOrdinary, newLifecycle, inserted := 0, 0, 0
	_, err = archivepkg.VerifyEach(destination, key, checkpointPath, func(record archivepkg.Record) error {
		observation, err := decodeObservation(string(record.Payload))
		if err != nil || observation.EventID.String() != record.ID {
			return archivepkg.ErrIntegrity
		}
		lane := OrdinaryLane
		if observation.Lifecycle != nil {
			lane = LifecycleLane
		}
		var existingPayload string
		var existingLane Lane
		err = tx.QueryRowContext(ctx, "SELECT payload,lane FROM outbox WHERE id=?", observation.EventID.String()).Scan(&existingPayload, &existingLane)
		if errors.Is(err, sql.ErrNoRows) {
			if lane == LifecycleLane {
				newLifecycle++
				if lifecycleCount+newLifecycle > value.Limit {
					return ErrArchiveCapacity
				}
			} else {
				newOrdinary++
				if ordinaryCount+newOrdinary > value.Limit {
					return ErrArchiveCapacity
				}
			}
			result, insertErr := tx.ExecContext(ctx, "INSERT INTO outbox(id,payload,created,lane) VALUES(?,?,?,?)", observation.EventID.String(), string(record.Payload), model.Epoch(record.CreatedAt), lane)
			if insertErr != nil {
				return insertErr
			}
			changed, insertErr := result.RowsAffected()
			if insertErr != nil {
				return insertErr
			}
			inserted += int(changed)
			return nil
		}
		if err != nil {
			return err
		}
		if existingPayload != string(record.Payload) || existingLane != lane {
			return ErrArchiveConflict
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return inserted, nil
}

// UpdateEvidence preserves queue position and event identity during a local
// envelope migration. The transaction also preserves all other payload fields.
func (value *Outbox) UpdateEvidence(ctx context.Context, eventID, sealed string) error {
	value.mu.Lock()
	defer value.mu.Unlock()
	tx, err := value.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var raw string
	if err := tx.QueryRowContext(ctx, "SELECT payload FROM outbox WHERE id=?", eventID).Scan(&raw); err != nil {
		return err
	}
	observation, err := decodeObservation(raw)
	if err != nil {
		return err
	}
	if observation.EventID.String() != eventID {
		return errors.New("outbox event identity mismatch")
	}
	observation.Evidence = sealed
	if err := observation.Validate(); err != nil {
		return err
	}
	payload, err := json.Marshal(observation)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE outbox SET payload=? WHERE id=?", string(payload), eventID); err != nil {
		return err
	}
	return tx.Commit()
}

func (value *Outbox) Pending(ctx context.Context) (int, error) {
	var count int
	err := value.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM outbox").Scan(&count)
	return count, err
}

// Usage reads both lane depths from the transaction-maintained counters and
// the oldest timestamps from the lane index in a single snapshot. A missing
// counter is an error so the node cannot report an unknown depth as zero.
func (value *Outbox) Usage(ctx context.Context) (model.QueueUsage, error) {
	result := model.QueueUsage{Capacity: value.Limit, Refused: value.refused.Load()}
	err := value.DB.QueryRowContext(ctx, `
 SELECT (SELECT depth FROM outbox_depth WHERE lane='ordinary'),
 (SELECT COALESCE(CAST(MIN(created) AS INTEGER),0) FROM outbox WHERE lane='ordinary'),
 (SELECT depth FROM outbox_depth WHERE lane='lifecycle'),
 (SELECT COALESCE(CAST(MIN(created) AS INTEGER),0) FROM outbox WHERE lane='lifecycle')`).
		Scan(&result.Ordinary.Depth, &result.Ordinary.Oldest, &result.Lifecycle.Depth, &result.Lifecycle.Oldest)
	return result, err
}

func (value *Outbox) Stats(ctx context.Context) (QueueStats, error) {
	result := QueueStats{DeferredByStatus: map[int]int{}, CapacityPerLane: value.Limit, LaneRetries: map[Lane]LaneRetry{}}
	rows, err := value.DB.QueryContext(ctx, "SELECT lane,attempts>0,last_status,blocks_lane,COUNT(*),SUM(attempts),MAX(available_at) FROM outbox GROUP BY lane,attempts>0,last_status,blocks_lane")
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var lane Lane
		var deferred, blocksLane bool
		var status, count, attempts int
		var retryAt float64
		if err := rows.Scan(&lane, &deferred, &status, &blocksLane, &count, &attempts, &retryAt); err != nil {
			return result, err
		}
		if lane == LifecycleLane {
			result.Lifecycle += count
		} else {
			result.Ordinary += count
		}
		if deferred {
			result.RetryAttempts += attempts
			result.Deferred += count
			result.DeferredByStatus[status] += count
		}
		if blocksLane && retryAt >= result.LaneRetries[lane].RetryAt {
			result.LaneRetries[lane] = LaneRetry{RetryAt: retryAt, Status: status, Attempts: attempts}
		}
	}
	result.OrdinaryRemaining = max(0, value.Limit-result.Ordinary)
	result.LifecycleRemaining = max(0, value.Limit-result.Lifecycle)
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return result, err
	}
	err = value.DB.QueryRowContext(ctx, `SELECT tracked_since,capacity_refusals,live_response_unavailable,last_live_response_unavailable
 FROM outbox_recovery WHERE id=1`).Scan(&result.Recovery.TrackedSince, &result.Recovery.CapacityRefusals,
		&result.Recovery.LiveResponseUnavailable, &result.Recovery.LastLiveResponseUnavailable)
	return result, err
}

// RecordUnavailableResponse tracks a failed active reply without retaining a
// request, a response body, or a session reference. Queue replay never resets it.
func (value *Outbox) RecordUnavailableResponse(ctx context.Context) error {
	_, err := value.DB.ExecContext(ctx, `UPDATE outbox_recovery
 SET live_response_unavailable=live_response_unavailable+1,
     last_live_response_unavailable=MAX(last_live_response_unavailable,?) WHERE id=1`, model.Epoch(time.Now()))
	return err
}

// Next preserves FIFO among eligible records in a lane. A 429/503 retry gates
// the entire lane; payload rejections only defer their individual record.
func (value *Outbox) Next(ctx context.Context, lane Lane, now time.Time) (model.Observation, bool, error) {
	if lane != OrdinaryLane && lane != LifecycleLane {
		return model.Observation{}, false, errors.New("invalid outbox lane")
	}
	var id, payload string
	err := value.DB.QueryRowContext(ctx, `SELECT id,payload FROM outbox WHERE lane=? AND available_at<=?
 AND NOT EXISTS (SELECT 1 FROM outbox WHERE lane=? AND blocks_lane=1 AND available_at>?)
 ORDER BY created,id LIMIT 1`, lane, model.Epoch(now), lane, model.Epoch(now)).Scan(&id, &payload)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Observation{}, false, nil
	}
	if err != nil {
		return model.Observation{}, false, err
	}
	observation, err := decodeObservation(payload)
	if err == nil && observation.EventID.String() != id {
		err = errors.New("outbox event identity mismatch")
	}
	if err != nil {
		return model.Observation{}, false, &StoredRecordError{ID: id, Err: err}
	}
	return observation, true, nil
}

func (value *Outbox) Defer(ctx context.Context, id string, status int, until time.Time) error {
	if status != 0 && status != 400 && status != 409 && status != 422 {
		return errors.New("only invalid payloads may be deferred")
	}
	result, err := value.DB.ExecContext(ctx, "UPDATE outbox SET available_at=?,attempts=attempts+1,last_status=?,blocks_lane=0 WHERE id=?",
		model.Epoch(until), status, id)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed != 1 {
		return errors.New("deferred outbox record is missing")
	}
	return nil
}

// RetryLater persists backpressure on the current head. It never deletes or
// moves evidence, and a process restart cannot bypass the retry deadline.
func (value *Outbox) RetryLater(ctx context.Context, id string, status int, retryAfter time.Duration, now time.Time) error {
	if status != 429 && status != 503 {
		return errors.New("only throttling or temporary unavailability may delay a lane")
	}
	value.mu.Lock()
	defer value.mu.Unlock()
	tx, err := value.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var attempts int
	if err := tx.QueryRowContext(ctx, "SELECT attempts FROM outbox WHERE id=?", id).Scan(&attempts); err != nil {
		return err
	}
	delay := time.Second << min(max(attempts, 0), 9)
	if retryAfter > delay {
		delay = retryAfter
	}
	if delay > 5*time.Minute {
		delay = 5 * time.Minute
	}
	if _, err := tx.ExecContext(ctx, "UPDATE outbox SET available_at=?,attempts=attempts+1,last_status=?,blocks_lane=1 WHERE id=?",
		model.Epoch(now.Add(delay)), status, id); err != nil {
		return err
	}
	return tx.Commit()
}

const maxBatchSize = 50

func (value *Outbox) Batch(ctx context.Context) ([]model.Observation, error) {
	rows, err := value.DB.QueryContext(ctx, "SELECT payload FROM outbox ORDER BY created,id LIMIT ?", maxBatchSize)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []model.Observation{}
	for rows.Next() {
		var payload string
		if err := rows.Scan(&payload); err != nil {
			return nil, err
		}
		observation, err := decodeObservation(payload)
		if err != nil {
			return nil, err
		}
		result = append(result, observation)
	}
	return result, rows.Err()
}

func decodeObservation(payload string) (model.Observation, error) {
	var observation model.Observation
	decoder := json.NewDecoder(strings.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&observation); err != nil {
		return model.Observation{}, err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return model.Observation{}, errors.New("trailing outbox document")
	}
	return observation, observation.Validate()
}
