package store

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sqliteutil"

	_ "modernc.org/sqlite"
)

const SchemaVersion = 23

const schema = `
CREATE TABLE IF NOT EXISTS sessions (
 id TEXT PRIMARY KEY, sensor_id TEXT NOT NULL, session_key TEXT NOT NULL,
 peer_ref TEXT NOT NULL, transport TEXT NOT NULL, first_seen REAL NOT NULL,
 last_seen REAL NOT NULL, steps INTEGER NOT NULL, state TEXT NOT NULL,
 score INTEGER NOT NULL, classification TEXT NOT NULL, signals TEXT NOT NULL,
 cwd TEXT NOT NULL, canary TEXT NOT NULL, targets TEXT NOT NULL,
 correlation_key TEXT NOT NULL DEFAULT '',
 key_scheme TEXT NOT NULL DEFAULT '',
 UNIQUE(sensor_id, session_key)
);
CREATE TABLE IF NOT EXISTS events (
 id TEXT PRIMARY KEY, session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
 seq INTEGER NOT NULL, created REAL NOT NULL, target TEXT NOT NULL,
 method TEXT NOT NULL, signals TEXT NOT NULL, state TEXT NOT NULL,
 score INTEGER NOT NULL, response TEXT NOT NULL, llm_done INTEGER NOT NULL DEFAULT 0,
 UNIQUE(session_id, seq)
);
CREATE INDEX IF NOT EXISTS events_created ON events(created);

CREATE TABLE IF NOT EXISTS scenario_deployments(
 scenario_id TEXT NOT NULL,node_id TEXT NOT NULL,stage TEXT NOT NULL,revision INTEGER NOT NULL,
 updated REAL NOT NULL,PRIMARY KEY(scenario_id,node_id,stage));
CREATE TABLE IF NOT EXISTS scenario_assignments(
 scenario_id TEXT NOT NULL,node_id TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
 desired_revision INTEGER NOT NULL CHECK(desired_revision>0),desired_sha256 TEXT NOT NULL CHECK(length(desired_sha256)=64),
 version INTEGER NOT NULL CHECK(version>0),updated REAL NOT NULL,
 reported_revision INTEGER NOT NULL DEFAULT 0,reported_sha256 TEXT NOT NULL DEFAULT '',reported_at REAL NOT NULL DEFAULT 0,
 applied_revision INTEGER NOT NULL DEFAULT 0,applied_sha256 TEXT NOT NULL DEFAULT '',applied_at REAL NOT NULL DEFAULT 0,
 PRIMARY KEY(scenario_id,node_id));
CREATE TABLE IF NOT EXISTS requests (
 event_id TEXT PRIMARY KEY REFERENCES events(id) ON DELETE CASCADE,
 fingerprint TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS sessions_recent ON sessions(last_seen DESC);
CREATE TABLE IF NOT EXISTS policy (id INTEGER PRIMARY KEY CHECK(id=1), value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS audit (
 id INTEGER PRIMARY KEY, created REAL NOT NULL, action TEXT NOT NULL,
 detail TEXT NOT NULL, previous TEXT NOT NULL, hash TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS audit_scene ON audit(action,id) WHERE action IN ('scene_state','scene_generated');
CREATE INDEX IF NOT EXISTS audit_by_action ON audit(action,id);
CREATE INDEX IF NOT EXISTS audit_by_actor ON audit(CASE WHEN json_valid(detail) THEN json_extract(detail,'$.actor') END,id);
CREATE INDEX IF NOT EXISTS audit_by_time ON audit(created,id);
CREATE TABLE IF NOT EXISTS budget (
 day TEXT NOT NULL, session_id TEXT NOT NULL, calls INTEGER NOT NULL,
 PRIMARY KEY(day, session_id)
);
CREATE TABLE IF NOT EXISTS sensors (
 id TEXT PRIMARY KEY, last_seen REAL NOT NULL, pending INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS nodes (
 id TEXT PRIMARY KEY, label TEXT NOT NULL, token_hash TEXT NOT NULL UNIQUE,
 persona_seed TEXT NOT NULL, version INTEGER NOT NULL, created REAL NOT NULL,
 revoked INTEGER NOT NULL DEFAULT 0, evidence_key TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS node_policies (
 node_id TEXT PRIMARY KEY REFERENCES nodes(id), value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS event_evidence (
 event_id TEXT PRIMARY KEY REFERENCES events(id) ON DELETE CASCADE,
 node_id TEXT NOT NULL REFERENCES nodes(id), sealed TEXT NOT NULL, source_ref TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS evidence_source ON event_evidence(source_ref);
CREATE TABLE IF NOT EXISTS alerts (
 id TEXT PRIMARY KEY, session_id TEXT NOT NULL UNIQUE REFERENCES sessions(id) ON DELETE CASCADE,
 severity TEXT NOT NULL, status TEXT NOT NULL, created REAL NOT NULL, updated REAL NOT NULL,
 version INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS containment (
 session_id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
 sensor_id TEXT NOT NULL, peer_ref TEXT NOT NULL, expires_at REAL NOT NULL,
 created REAL NOT NULL
);
CREATE TABLE IF NOT EXISTS agent_baselines (
 node_id TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
 agent_ref TEXT NOT NULL, actions TEXT NOT NULL, resources TEXT NOT NULL,
 decoys TEXT NOT NULL, max_actions_10m INTEGER NOT NULL,
 version INTEGER NOT NULL, updated REAL NOT NULL,
 PRIMARY KEY(node_id, agent_ref)
);
CREATE TABLE IF NOT EXISTS agent_events (
 id TEXT PRIMARY KEY, node_id TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
 agent_ref TEXT NOT NULL, principal_ref TEXT NOT NULL, execution_ref TEXT NOT NULL, action TEXT NOT NULL,
 resource_ref TEXT NOT NULL, source_ref TEXT NOT NULL DEFAULT '', decoy INTEGER NOT NULL, risk INTEGER NOT NULL,
 decision TEXT NOT NULL, reasons TEXT NOT NULL, evidence TEXT NOT NULL,
 created REAL NOT NULL
);
CREATE INDEX IF NOT EXISTS agent_events_recent ON agent_events(created DESC);
CREATE INDEX IF NOT EXISTS agent_events_node ON agent_events(node_id, created DESC);

`

type Store struct {
	DB               *sql.DB
	Path             string
	AuditKey         []byte
	paired           bool
	replica          *replica
	ingest           ingestQueue
	observations     observationStatements
	summary          summaryCache
	writeMu          writerGate
	regressionsReady atomic.Bool
	ingressReady     atomic.Bool
	lockWaitNanos    atomic.Uint64
	beginWaitNanos   atomic.Uint64
	writeStarts      atomic.Uint64
	writeStats       writeStats
}

type Session struct {
	ID, SensorID, SessionKey, PeerRef, Transport string
	// Legacy first-key hint. Never use it to attribute an individual event.
	CorrelationKey      string
	KeyScheme           string
	FirstSeen, LastSeen float64
	Steps               int
	State               string
	Score               int
	Classification      string
	Signals             []string
	CWD, Canary         string
	Targets             []string
}

type Event struct {
	ID, SessionID, Target, Method, State string
	CommandRef                           string
	// CredentialID and PlacementID attribute a planted-credential use.
	CredentialID, PlacementID string
	CorrelationKey, KeyScheme string
	Disclosures               []model.Disclosure
	Seq, Score                int
	Created                   float64
	Signals                   []string
	Response                  []byte
}

type Existing struct {
	SensorID, SessionKey, Fingerprint string
	Response                          []byte
	NarrativeDone                     bool
}

func Open(ctx context.Context, path, auditKey string) (*Store, error) {
	return openStore(ctx, path, auditKey, false)
}

// OpenStagedBackup upgrades a private restore copy. A live paired primary
// must keep its original guards and manifest until cutover.
func OpenStagedBackup(ctx context.Context, path, auditKey string) (*Store, error) {
	return openStore(ctx, path, auditKey, true)
}

func openStore(ctx context.Context, path, auditKey string, staged bool) (*Store, error) {
	if strings.TrimSpace(path) == "" || auditKey == "" {
		return nil, errors.New("database path and audit key are required")
	}
	if err := privatefile.EnsureStateDatabase(path); err != nil {
		return nil, err
	}
	query := url.Values{}
	query.Set("mode", "rw")
	query.Add("_pragma", "foreign_keys(ON)")
	query.Add("_pragma", "busy_timeout(5000)")
	query.Add("_pragma", "journal_mode(WAL)")
	query.Add("_pragma", "synchronous(FULL)")
	query.Add("_txlock", "immediate")
	dsn, err := sqliteutil.DSN(path, query)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(8)
	db.SetConnMaxLifetime(time.Hour)
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, err
	}
	value := &Store{DB: db, Path: path, AuditKey: []byte(auditKey)}
	if err := value.initialize(ctx, staged); err != nil {
		db.Close()
		return nil, err
	}
	if err := value.prepareObservations(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return value, nil
}

func (value *Store) initialize(ctx context.Context, staged bool) error {
	var version int
	if err := value.DB.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version < 0 || version > SchemaVersion {
		return fmt.Errorf("unsupported database schema %d (maximum %d); use the matching release or restore a pre-upgrade backup", version, SchemaVersion)
	}
	if version == SchemaVersion {
		if err := VerifyControlAuthority(ctx, value.DB); err != nil {
			return err
		}
	}
	var hasPairTable bool
	if err := value.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='recovery_pair')").Scan(&hasPairTable); err != nil {
		return err
	}
	if hasPairTable || version == SchemaVersion {
		if err := value.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM recovery_pair)").Scan(&value.paired); err != nil {
			return err
		}
	}
	if value.paired {
		if version == SchemaVersion {
			return nil
		}
		if !staged {
			return fmt.Errorf("%w: restore a verified schema %d backup into an empty directory before upgrading the paired store", ErrReplica, version)
		}
		if err := value.detachRestoredPair(ctx); err != nil {
			return err
		}
	}
	if _, err := value.DB.ExecContext(ctx, schema+pairSchema+investigationScopeIndexSQL); err != nil {
		return err
	}
	for _, column := range []string{"credential_id", "placement_id"} {
		hasColumn, err := tableHasColumn(ctx, value.DB, "events", column)
		if err != nil {
			return err
		}
		if !hasColumn {
			if _, err := value.DB.ExecContext(ctx, "ALTER TABLE events ADD COLUMN "+column+" TEXT NOT NULL DEFAULT ''"); err != nil {
				return err
			}
		}
	}
	hasCorrelation, err := tableHasColumn(ctx, value.DB, "sessions", "correlation_key")
	if err != nil {
		return err
	}
	if !hasCorrelation {
		if _, err := value.DB.ExecContext(ctx, "ALTER TABLE sessions ADD COLUMN correlation_key TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
	}
	hasScheme, err := tableHasColumn(ctx, value.DB, "sessions", "key_scheme")
	if err != nil {
		return err
	}
	if !hasScheme {
		if _, err := value.DB.ExecContext(ctx, "ALTER TABLE sessions ADD COLUMN key_scheme TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
	}
	hasEvidence, err := tableHasColumn(ctx, value.DB, "nodes", "evidence_key")
	if err != nil {
		return err
	}
	if !hasEvidence {
		if _, err := value.DB.ExecContext(ctx, "ALTER TABLE nodes ADD COLUMN evidence_key TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
	}
	hasSourceRef, err := tableHasColumn(ctx, value.DB, "agent_events", "source_ref")
	if err != nil {
		return err
	}
	if !hasSourceRef {
		if _, err := value.DB.ExecContext(ctx, "ALTER TABLE agent_events ADD COLUMN source_ref TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
	}
	hasExecutionRef, err := tableHasColumn(ctx, value.DB, "agent_events", "execution_ref")
	if err != nil {
		return err
	}
	if !hasExecutionRef {
		if _, err := value.DB.ExecContext(ctx, "ALTER TABLE agent_events ADD COLUMN execution_ref TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
	}
	if _, err := value.DB.ExecContext(ctx, operationsSchema); err != nil {
		return err
	}
	if err := value.migrateOperations(ctx); err != nil {
		return err
	}
	hasDeliveryState, err := tableHasColumn(ctx, value.DB, "decoy_hit_outcomes", "delivery_state")
	if err != nil {
		return err
	}
	if !hasDeliveryState {
		if _, err := value.DB.ExecContext(ctx, "ALTER TABLE decoy_hit_outcomes ADD COLUMN delivery_state TEXT NOT NULL DEFAULT 'unknown'"); err != nil {
			return err
		}
	}
	if _, err := value.DB.ExecContext(ctx, sourceRulesSchema); err != nil {
		return err
	}
	if err := value.ensureGateway(ctx); err != nil {
		return err
	}
	if _, err := value.DB.ExecContext(ctx, sshLifecycleSchema); err != nil {
		return err
	}
	if _, err := value.DB.ExecContext(ctx, activitySchema); err != nil {
		return err
	}
	encoded, err := canonical.Marshal(model.Policy{Version: 1, Mode: "observe", SamplePercent: 100})
	if err != nil {
		return err
	}
	// Schema 8 preserves retired, wrapped node keys without rewriting evidence.
	if err := value.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS node_evidence_key_history (
 node_id TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
 retired_version INTEGER NOT NULL CHECK(retired_version>0),
 wrapped_key TEXT NOT NULL CHECK(length(wrapped_key)>0), retired_at REAL NOT NULL,
 PRIMARY KEY(node_id,retired_version)
);`)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, handoffSchema+riskSchema+scenarioWorkflowSchema+notificationPolicySchema+credentialSchema+handoffRevocationSchema+caseSchema+caseAdvisoryReviewSchema); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, caseAssignmentSchema+evidenceAccessSchema); err != nil {
			return err
		}
		// UNIQUE(session_id,seq) already provides an identical ordered index.
		if _, err = tx.ExecContext(ctx, "DROP INDEX IF EXISTS events_session"); err != nil {
			return err
		}
		if err := migrateCapacity(ctx, tx); err != nil {
			return err
		}
		if err := migrateWorkflowSummary(ctx, tx); err != nil {
			return err
		}
		if err := migrateSIEM(ctx, tx); err != nil {
			return err
		}
		// Commit the initial authority with the schema marker. A crash must
		// not leave a new current-version database without its policy row.
		if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO policy(id,value) VALUES(1,?)", string(encoded)); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version=%d", SchemaVersion))
		return err
	}); err != nil {
		return err
	}
	return nil
}

func tableHasColumn(ctx context.Context, db *sql.DB, table, column string) (bool, error) {
	rows, err := db.QueryContext(ctx, "PRAGMA table_info("+table+")")
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid, notNull, primary int
		var name, dataType string
		var defaultValue any
		if err := rows.Scan(&cid, &name, &dataType, &notNull, &defaultValue, &primary); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

func (value *Store) Close() error {
	if value.replica != nil && value.replica.checkpoint != nil {
		value.replica.checkpoint.stop()
	}
	value.writeMu.Lock()
	defer value.writeMu.Unlock()
	value.observations.close()
	if value.replica != nil {
		if err := value.replica.writer.Close(); err != nil && !errors.Is(err, sql.ErrConnDone) {
			return errors.Join(err, value.DB.Close())
		}
	}
	return value.DB.Close()
}

func (value *Store) Read(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := value.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	return fn(tx)
}

func (value *Store) Write(ctx context.Context, fn func(*sql.Tx) error) error {
	return value.writeCounted(ctx, nil, fn)
}

// A classified attempt counts at exactly the same boundary as writeStarts,
// including BeginTx failures and excluding preflight replica refusals.
func (value *Store) writeCounted(ctx context.Context, class *atomic.Uint64, fn func(*sql.Tx) error) error {
	// BEGIN IMMEDIATE also covers other processes sharing the database. The
	// in-process lock keeps high-contention API writes deterministic and avoids
	// spending the SQLite busy timeout competing with ourselves.
	queued := time.Now()
	if err := value.writeMu.lock(ctx, true); err != nil {
		if errors.Is(err, ErrWriteQueueFull) {
			value.writeStats.writeRefused.Add(1)
		} else {
			value.writeStats.writeCanceled.Add(1)
		}
		return err
	}
	wait := time.Since(queued)
	defer value.writeMu.Unlock()
	return value.writeLocked(ctx, class, wait, fn)
}

// The caller owns writeMu. A waiting ingestion leader may take its bounded
// batch only once it actually owns this mutex, before opening the transaction.
func (value *Store) writeLocked(ctx context.Context, class *atomic.Uint64, wait time.Duration, fn func(*sql.Tx) error) error {
	acquired := time.Now()
	if !value.ReplicaReady() {
		return ErrReplica
	}
	begin := value.DB.BeginTx
	if value.replica != nil {
		begin = value.replica.writer.BeginTx
	}
	tx, err := begin(ctx, &sql.TxOptions{})
	beginWait := time.Since(acquired)
	value.lockWaitNanos.Add(uint64(wait))
	value.beginWaitNanos.Add(uint64(beginWait))
	value.writeStats.mutexWait.observe(wait)
	value.writeStats.beginWait.observe(beginWait)
	value.writeStarts.Add(1)
	if class != nil {
		class.Add(1)
	}
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var before int64
	if value.replica != nil {
		if err = tx.QueryRowContext(ctx, `UPDATE main.recovery_pair SET writing=1 WHERE id=1 AND writing=0 AND
            commit_id=(SELECT commit_id FROM recovery.manifest WHERE id=1) RETURNING total_changes()`).Scan(&before); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				value.replica.failed.Store(true)
				return ErrReplica
			}
			return err
		}
	}
	timelineFrom := value.summary.timeline.beginCapture(ctx, tx)
	started := time.Now()
	applyErr := fn(tx)
	applied := time.Since(started)
	value.writeStats.applyNanos.Add(uint64(applied))
	value.writeStats.apply.observe(applied)
	if applyErr != nil {
		return applyErr
	}
	delta := captureTimeline(ctx, tx, timelineFrom)
	if value.replica == nil {
		if err := value.commitTimed(tx); err != nil {
			return err
		}
		value.summary.timeline.changes.committed(delta)
		return nil
	}
	// The RETURNING expression ran before SQLite counted the guard update.
	// Pure policy reads and exact retries do not need a new durable commit.
	var after int64
	if err = tx.QueryRowContext(ctx, "SELECT total_changes()").Scan(&after); err != nil {
		return err
	}
	if after == before+1 {
		if !value.ReplicaReady() {
			return ErrReplica
		}
		return tx.Rollback()
	}
	advanced := time.Now()
	err = value.advanceReplica(ctx, tx)
	manifestWait := time.Since(advanced)
	value.writeStats.manifestNanos.Add(uint64(manifestWait))
	value.writeStats.manifest.observe(manifestWait)
	if err != nil {
		if errors.Is(err, ErrReplica) && ctx.Err() == nil {
			value.replica.failed.Store(true)
		}
		return err
	}
	if err = value.commitTimed(tx); err != nil {
		if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			value.replica.failed.Store(true)
		}
		return err
	}
	if !value.ReplicaReady() {
		return ErrReplica
	}
	value.summary.timeline.changes.committed(delta)
	return nil
}
func (value *Store) Audit(ctx context.Context, tx *sql.Tx, action string, detail map[string]any) error {
	detail = attributedDetails(ctx, detail)
	if err := value.bindEvidenceApproval(ctx, tx, action, detail); err != nil {
		return err
	}
	body, err := canonical.Marshal(detail)
	if err != nil {
		return err
	}
	var sequence int
	var previous string
	err = tx.QueryRowContext(ctx, "SELECT id,hash FROM audit ORDER BY id DESC LIMIT 1").Scan(&sequence, &previous)
	if errors.Is(err, sql.ErrNoRows) {
		sequence, previous = 0, strings.Repeat("0", 64)
	} else if err != nil {
		return err
	}
	sequence++
	created := model.Epoch(time.Now())
	message, err := canonical.Marshal([]any{sequence, created, action, string(body), previous})
	if err != nil {
		return err
	}
	mac := hmac.New(sha256.New, value.AuditKey)
	mac.Write(message)
	signature := hex.EncodeToString(mac.Sum(nil))
	result, err := tx.ExecContext(ctx, "INSERT INTO audit(id,created,action,detail,previous,hash) VALUES(?,?,?,?,?,?)",
		sequence, created, action, string(body), previous, signature)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return errors.New("audit append did not write exactly one row")
	}
	return nil
}

func (value *Store) readPolicyTx(ctx context.Context, tx *sql.Tx, nodeID string) (model.Policy, bool, error) {
	var raw string
	var scoped bool
	if err := tx.StmtContext(ctx, value.observations.policy).QueryRowContext(ctx, nodeID).Scan(&raw, &scoped); err != nil {
		return model.Policy{}, false, err
	}
	var result model.Policy
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		return model.Policy{}, false, err
	}
	return result, scoped, nil
}

func (value *Store) PolicyTx(ctx context.Context, tx *sql.Tx, nodeID string) (model.Policy, error) {
	policy, _, err := value.policyTx(ctx, tx, nodeID)
	return policy, err
}

func (value *Store) Policy(ctx context.Context, nodeID string) (model.Policy, error) {
	policy, _, err := value.PolicyWithOverride(ctx, nodeID)
	return policy, err
}

func (value *Store) policyTx(ctx context.Context, tx *sql.Tx, nodeID string) (model.Policy, bool, error) {
	result, scoped, err := value.readPolicyTx(ctx, tx, nodeID)
	if err != nil {
		return model.Policy{}, false, err
	}
	if result.ExpiresAt != nil && *result.ExpiresAt <= model.Epoch(time.Now()) {
		result = model.Policy{Version: result.Version + 1, Mode: "observe", SamplePercent: result.SamplePercent}
		encoded, err := canonical.Marshal(result)
		if err != nil {
			return model.Policy{}, false, err
		}
		if scoped {
			_, err = tx.ExecContext(ctx, "UPDATE node_policies SET value=? WHERE node_id=?", string(encoded), nodeID)
		} else {
			_, err = tx.ExecContext(ctx, "UPDATE policy SET value=? WHERE id=1", string(encoded))
		}
		if err != nil {
			return model.Policy{}, false, err
		}
		if err := value.Audit(ctx, tx, "policy_expired", map[string]any{"version": result.Version, "node_id": nodeID}); err != nil {
			return model.Policy{}, false, err
		}
	}
	return result, scoped, nil
}

// PolicyWithOverride reads the effective policy and its source in one
// snapshot. An expired policy still uses the audited write path.
func (value *Store) PolicyWithOverride(ctx context.Context, nodeID string) (model.Policy, bool, error) {
	if !value.ReplicaReady() {
		return model.Policy{}, false, ErrReplica
	}
	var result model.Policy
	var scoped bool
	err := value.Read(ctx, func(tx *sql.Tx) error {
		var err error
		result, scoped, err = value.readPolicyTx(ctx, tx, nodeID)
		return err
	})
	if err != nil || result.ExpiresAt == nil || *result.ExpiresAt > model.Epoch(time.Now()) {
		return result, scoped, err
	}
	// Recheck after acquiring the write transaction. A policy may have been
	// replaced since our read, and expiration must be committed and audited once.
	err = value.Write(ctx, func(tx *sql.Tx) error {
		var err error
		result, scoped, err = value.policyTx(ctx, tx, nodeID)
		return err
	})
	return result, scoped, err
}

func (value *Store) ChangePolicy(ctx context.Context, change model.PolicyChange, nodeID string) (model.Policy, bool, error) {
	var result model.Policy
	changed := false
	err := value.Write(ctx, func(tx *sql.Tx) error {
		current, err := value.PolicyTx(ctx, tx, nodeID)
		if err != nil {
			return err
		}
		if current.Version != change.ExpectedVersion {
			return nil
		}
		expires := model.Epoch(time.Now()) + float64(change.TTLSeconds)
		result = model.Policy{Version: current.Version + 1, Mode: change.Mode,
			ChallengeEnabled: change.ChallengeEnabled, SamplePercent: change.SamplePercent,
			NarrativeProfile: change.NarrativeProfile, ExpiresAt: &expires}
		encoded, err := canonical.Marshal(result)
		if err != nil {
			return err
		}
		if nodeID != "" {
			_, err = tx.ExecContext(ctx, "INSERT INTO node_policies(node_id,value) VALUES(?,?) ON CONFLICT(node_id) DO UPDATE SET value=excluded.value", nodeID, string(encoded))
		} else {
			_, err = tx.ExecContext(ctx, "UPDATE policy SET value=? WHERE id=1", string(encoded))
		}
		if err != nil {
			return err
		}
		detail := map[string]any{"version": result.Version, "mode": result.Mode,
			"challenge_enabled": result.ChallengeEnabled, "sample_percent": result.SamplePercent,
			"narrative_profile": result.NarrativeProfile,
			"expires_at":        expires, "node_id": nodeID}
		if err := value.Audit(ctx, tx, "policy_changed", detail); err != nil {
			return err
		}
		changed = true
		return nil
	})
	return result, changed, err
}

func (value *Store) SessionTx(ctx context.Context, tx *sql.Tx, sensorID, sessionKey string) (Session, bool, error) {
	var result Session
	var signals, targets string
	err := tx.StmtContext(ctx, value.observations.session).QueryRowContext(ctx, sensorID, sessionKey).Scan(
		&result.ID, &result.SensorID, &result.SessionKey, &result.PeerRef, &result.Transport,
		&result.FirstSeen, &result.LastSeen, &result.Steps, &result.State, &result.Score,
		&result.Classification, &signals, &result.CWD, &result.Canary, &targets, &result.CorrelationKey, &result.KeyScheme)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, false, nil
	}
	if err != nil {
		return Session{}, false, err
	}
	if err := json.Unmarshal([]byte(signals), &result.Signals); err != nil {
		return Session{}, false, err
	}
	if err := json.Unmarshal([]byte(targets), &result.Targets); err != nil {
		return Session{}, false, err
	}
	return result, true, nil
}

func (value *Store) SaveSession(ctx context.Context, tx *sql.Tx, session Session) error {
	signals, err := json.Marshal(session.Signals)
	if err != nil {
		return err
	}
	targets, err := json.Marshal(session.Targets)
	if err != nil {
		return err
	}
	_, err = tx.StmtContext(ctx, value.observations.saveSession).ExecContext(ctx,
		session.ID, session.SensorID, session.SessionKey, session.PeerRef, session.Transport,
		session.FirstSeen, session.LastSeen, session.Steps, session.State, session.Score,
		session.Classification, string(signals), session.CWD, session.Canary, string(targets), session.CorrelationKey, session.KeyScheme)
	return err
}

func (value *Store) CountEvents(ctx context.Context, tx *sql.Tx) (int, error) {
	var count int
	err := tx.StmtContext(ctx, value.observations.count).QueryRowContext(ctx).Scan(&count)
	return count, err
}

func (value *Store) ExistingEvent(ctx context.Context, tx *sql.Tx, eventID string) (Existing, bool, error) {
	var result Existing
	var response string
	err := tx.StmtContext(ctx, value.observations.existing).QueryRowContext(ctx, eventID).Scan(
		&response, &result.SensorID, &result.SessionKey, &result.Fingerprint, &result.NarrativeDone)
	if errors.Is(err, sql.ErrNoRows) {
		return Existing{}, false, nil
	}
	result.Response = []byte(response)
	return result, err == nil, err
}

func (value *Store) InsertEvent(ctx context.Context, tx *sql.Tx, event Event, fingerprint, nodeID, envelope, sourceRef string) error {
	signals, _ := json.Marshal(event.Signals)
	_, err := tx.StmtContext(ctx, value.observations.event).ExecContext(ctx, event.ID, event.SessionID, event.Seq, event.Created,
		event.Target, event.Method, string(signals), event.State, event.Score, string(event.Response), event.CredentialID, event.PlacementID)
	if err != nil {
		return err
	}
	if _, err := tx.StmtContext(ctx, value.observations.request).ExecContext(ctx, event.ID, fingerprint); err != nil {
		return err
	}
	if err := insertCredentialLinks(ctx, tx, event); err != nil {
		return err
	}
	if envelope != "" && nodeID != "" {
		_, err = tx.StmtContext(ctx, value.observations.evidence).ExecContext(ctx,
			event.ID, nodeID, envelope, sourceRef)
	}
	if err == nil && event.CommandRef != "" {
		if !ValidSourceRef(event.CommandRef) || envelope == "" || nodeID == "" {
			return errors.New("command fingerprint requires authenticated evidence")
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO event_commands(event_id,command_ref) VALUES(?,?)", event.ID, event.CommandRef)
	}
	if err != nil {
		return err
	}
	return value.observeWorkflowReceipt(ctx, tx, event)
}

func (value *Store) CachedReply(ctx context.Context, eventID string) (model.Reply, bool, error) {
	var encoded string
	var done bool
	err := value.DB.QueryRowContext(ctx, "SELECT response,llm_done FROM events WHERE id=?", eventID).Scan(&encoded, &done)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Reply{}, false, nil
	}
	if err != nil {
		return model.Reply{}, false, err
	}
	if !done {
		return model.Reply{}, false, nil
	}
	var reply model.Reply
	if err := json.Unmarshal([]byte(encoded), &reply); err != nil {
		return model.Reply{}, false, err
	}
	return reply, true, nil
}

// FinalizeEventReply chooses one authoritative reply even when multiple
// processes have handled the same observation. Exact retries read that result.
func (value *Store) FinalizeEventReply(ctx context.Context, eventID string, reply model.Reply) (model.Reply, error) {
	if err := reply.Validate(); err != nil {
		return model.Reply{}, err
	}
	encoded, err := json.Marshal(reply)
	if err != nil {
		return model.Reply{}, err
	}
	err = value.Ingest(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, "UPDATE events SET response=?,llm_done=1 WHERE id=? AND llm_done=0", string(encoded), eventID)
		if err != nil {
			return err
		}
		changed, err := result.RowsAffected()
		if err != nil || changed == 1 {
			return err
		}
		var saved string
		if err := tx.QueryRowContext(ctx, "SELECT response FROM events WHERE id=?", eventID).Scan(&saved); err != nil {
			return err
		}
		return json.Unmarshal([]byte(saved), &reply)
	})
	return reply, err
}

func (value *Store) Heartbeat(ctx context.Context, sensorID string, pending int) error {
	if sensorID == "" || pending < 0 || pending > 200000 {
		return errors.New("invalid heartbeat")
	}
	return value.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO sensors(id,last_seen,pending) VALUES(?,?,?)
      ON CONFLICT(id) DO UPDATE SET last_seen=excluded.last_seen,pending=excluded.pending`,
			sensorID, model.Epoch(time.Now()), pending)
		return err
	})
}

func (value *Store) Session(ctx context.Context, sessionID string, after int) (map[string]any, bool, error) {
	return value.SessionPage(ctx, sessionID, after, 200)
}

func (value *Store) SessionPage(ctx context.Context, sessionID string, after, limit int) (map[string]any, bool, error) {
	result := map[string]any{}
	err := value.Read(ctx, func(tx *sql.Tx) error {
		var id, sensorID, peerRef, transport, state, classification, signalsRaw string
		var firstSeen, lastSeen float64
		var steps, score int
		err := tx.QueryRowContext(ctx, `SELECT id,sensor_id,peer_ref,transport,first_seen,last_seen,steps,
          state,score,classification,signals FROM sessions WHERE id=?`, sessionID).Scan(
			&id, &sensorID, &peerRef, &transport, &firstSeen, &lastSeen, &steps, &state, &score, &classification, &signalsRaw)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		signals := []string{}
		if err := json.Unmarshal([]byte(signalsRaw), &signals); err != nil {
			return err
		}
		result = map[string]any{"id": id, "sensor_id": sensorID, "peer_ref": peerRef,
			"transport": transport, "first_seen": firstSeen, "last_seen": lastSeen, "steps": steps,
			"state": state, "score": score, "classification": classification, "signals": signals}
		rows, err := tx.QueryContext(ctx, `SELECT id,seq,created,target,method,signals,state,score,response
          FROM events WHERE session_id=? AND seq>? ORDER BY seq LIMIT ?`, sessionID, after, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		events := []map[string]any{}
		next := after
		for rows.Next() {
			var eventID, target, method, signalsText, eventState, response string
			var seq, eventScore int
			var created float64
			if err := rows.Scan(&eventID, &seq, &created, &target, &method, &signalsText, &eventState, &eventScore, &response); err != nil {
				return err
			}
			eventSignals := []string{}
			var reply map[string]any
			if json.Unmarshal([]byte(signalsText), &eventSignals) != nil || json.Unmarshal([]byte(response), &reply) != nil {
				return errors.New("corrupt event JSON")
			}
			if job.Target(target) || target == job.Receipt {
				if body, ok := reply["body"].(string); ok {
					reply["body"] = job.RedactReferences(body)
				}
			}
			events = append(events, map[string]any{"id": eventID, "seq": seq, "created": created,
				"target": target, "method": method, "signals": eventSignals, "state": eventState,
				"score": eventScore, "response": reply})
			next = seq
		}
		if err := rows.Err(); err != nil {
			return err
		}
		result["events"], result["next_seq"] = events, next
		return nil
	})
	return result, len(result) > 0, err
}

func (value *Store) Overview(ctx context.Context) (map[string]any, error) {
	now := model.Epoch(time.Now())
	var counters map[string]int
	var groups map[string]map[string]int
	var timeline []map[string]any
	err := value.Read(ctx, func(tx *sql.Tx) error {
		var err error
		counters, groups, err = dashboardCounts(ctx, tx, now)
		if err != nil {
			return err
		}
		timeline, err = dashboardTimeline(ctx, tx, now-86400)
		return err
	})
	if err != nil {
		return nil, err
	}
	coverage := map[string]int{"events_retained": counters["events"], "risk_assessed": counters["risk_assessed"]}
	delete(counters, "events")
	delete(counters, "agent_events")
	delete(counters, "risk_assessed")
	sensors := []map[string]any{}
	rows, err := value.DB.QueryContext(ctx, "SELECT id,last_seen,pending FROM sensors ORDER BY id")
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		var lastSeen float64
		var pending int
		if err := rows.Scan(&id, &lastSeen, &pending); err != nil {
			rows.Close()
			return nil, err
		}
		sensors = append(sensors, map[string]any{"id": id, "last_seen": lastSeen, "pending": pending})
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	policy, err := value.Policy(ctx, "")
	if err != nil {
		return nil, err
	}
	today := time.Now().UTC().Format("2006-01-02")
	var calls int
	if err := value.DB.QueryRowContext(ctx, "SELECT COALESCE(SUM(calls),0) FROM budget WHERE day=?", today).Scan(&calls); err != nil {
		return nil, err
	}
	recent, err := value.RecentEvents(ctx, 40)
	if err != nil {
		return nil, err
	}
	return map[string]any{"counters": counters, "classifications": groups["classification"], "policy": policy,
		"states": groups["state"], "protocols": groups["protocol"], "timeline": timeline, "sensors": sensors, "coverage": coverage,
		"recent": recent, "llm_calls_today": calls, "server_time": now}, nil
}

// RecentEvents is the operator feed: newest activity first, same shape Canary/HFish
// put on the home page (time, node, protocol, action).
func (value *Store) RecentEvents(ctx context.Context, limit int) ([]map[string]any, error) {
	if limit < 1 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	rows, err := value.DB.QueryContext(ctx, `SELECT e.id,e.created,e.session_id,s.sensor_id,s.peer_ref,s.transport,
		e.target,e.method,e.signals,COALESCE(e.credential_id,''),COALESCE(e.placement_id,''),s.classification
		FROM events e JOIN sessions s ON s.id=e.session_id ORDER BY e.created DESC, e.id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []map[string]any{}
	for rows.Next() {
		var id, sessionID, sensorID, peerRef, transport, target, method, signalsRaw, cred, place, class string
		var created float64
		if err := rows.Scan(&id, &created, &sessionID, &sensorID, &peerRef, &transport, &target, &method, &signalsRaw, &cred, &place, &class); err != nil {
			return nil, err
		}
		var signals []string
		if json.Unmarshal([]byte(signalsRaw), &signals) != nil {
			signals = []string{}
		}
		result = append(result, map[string]any{
			"id": id, "created": created, "session_id": sessionID, "sensor_id": sensorID,
			"peer_ref": peerRef, "transport": transport, "target": target, "method": method,
			"signals": signals, "credential_id": cred, "placement_id": place, "classification": class,
		})
	}
	return result, rows.Err()
}
func (value *Store) ReserveBudget(ctx context.Context, sessionID string, daily, perSession int) (bool, error) {
	return value.reserveBudget(ctx, sessionID, daily, perSession, nil)
}

func (value *Store) reserveBudget(ctx context.Context, sessionID string, daily, perSession int, reservation *modelCallReservation) (bool, error) {
	allowed := false
	err := value.Write(ctx, func(tx *sql.Tx) error {
		var total, current int
		today := time.Now().UTC().Format("2006-01-02")
		if reservation != nil {
			var exists bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM audit WHERE action IN ('model_call_reserved','model_call')
 AND CASE WHEN json_valid(detail) THEN json_extract(detail,'$.call_id') END=?)`, reservation.ID).Scan(&exists); err != nil {
				return err
			}
			if exists {
				return errors.New("duplicate model call reservation")
			}
		}
		if err := tx.QueryRowContext(ctx, "SELECT COALESCE(SUM(calls),0) FROM budget WHERE day=?", today).Scan(&total); err != nil {
			return err
		}
		if total >= daily {
			return nil
		}
		err := tx.QueryRowContext(ctx, "SELECT COALESCE(calls,0) FROM budget WHERE day=? AND session_id=?", today, sessionID).Scan(&current)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if current >= perSession {
			return nil
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO budget(day,session_id,calls) VALUES(?,?,1)
          ON CONFLICT(day,session_id) DO UPDATE SET calls=calls+1`, today, sessionID)
		if err != nil {
			return err
		}
		if reservation != nil {
			if err := value.Audit(ctx, tx, "model_call_reserved", map[string]any{
				"call_id": reservation.ID, "function": "narrative", "version": 1, "model": reservation.Model,
				"budget_day": today, "daily_call_budget": daily, "session_call_budget": perSession,
			}); err != nil {
				return err
			}
		}
		allowed = true
		return nil
	})
	return allowed && err == nil, err
}

func (value *Store) AuditEntries(ctx context.Context) ([]map[string]any, error) {
	rows, err := value.DB.QueryContext(ctx, "SELECT id,created,action,detail,previous,hash FROM audit ORDER BY id DESC LIMIT 100")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []map[string]any{}
	for rows.Next() {
		var id int
		var created float64
		var action, detail, previous, hash string
		if err := rows.Scan(&id, &created, &action, &detail, &previous, &hash); err != nil {
			return nil, err
		}
		result = append(result, map[string]any{"id": id, "created": created, "action": action,
			"detail": detail, "previous": previous, "hash": hash})
	}
	return result, rows.Err()
}

func (value *Store) VerifyAudit(ctx context.Context) (bool, error) {
	return value.verifyAudit(ctx, value.DB)
}

func (value *Store) verifyAudit(ctx context.Context, source auditSource) (bool, error) {
	rows, err := source.QueryContext(ctx, "SELECT id,created,action,detail,previous,hash FROM audit ORDER BY id")
	if err != nil {
		return false, err
	}
	defer rows.Close()
	previous, sequence := strings.Repeat("0", 64), 1
	var message bytes.Buffer
	mac := hmac.New(sha256.New, value.AuditKey)
	var digest [sha256.Size]byte
	var expected [sha256.Size * 2]byte
	for rows.Next() {
		var id int
		var created float64
		var action, detail, prior, signature string
		if err := rows.Scan(&id, &created, &action, &detail, &prior, &signature); err != nil {
			return false, err
		}
		if err := canonical.AuditMessage(&message, id, created, action, detail, previous); err != nil {
			return false, err
		}
		mac.Reset()
		mac.Write(message.Bytes())
		hex.Encode(expected[:], mac.Sum(digest[:0]))
		if id != sequence || prior != previous || !hmac.Equal([]byte(signature), expected[:]) {
			return false, nil
		}
		previous, sequence = signature, sequence+1
	}
	return true, rows.Err()
}

func (value *Store) Prune(ctx context.Context, days int) (int, error) {
	removed := 0
	err := value.Write(ctx, func(tx *sql.Tx) error {
		counts, err := value.deleteExpired(ctx, tx, time.Now().UTC(), days)
		if err != nil {
			return err
		}
		removed = int(counts["events"])
		history := counts["workflow_investigation_revisions"]
		reads := counts["swarm_read_results"]
		if removed > 0 || counts["agent_events"] > 0 || counts["ssh_lifecycle"] > 0 || history > 0 || reads > 0 {
			detail := map[string]any{"events": removed, "agent_events": counts["agent_events"], "ssh_lifecycle": counts["ssh_lifecycle"]}
			if history > 0 {
				detail["workflow_investigation_revisions"] = history
			}
			if reads > 0 {
				detail["swarm_read_results"] = reads
			}
			return value.Audit(ctx, tx, "retention_pruned", detail)
		}
		return nil
	})
	return removed, err
}
func (value *Store) ExportRows(ctx context.Context, limit int) ([]map[string]any, error) {
	rows, err := value.DB.QueryContext(ctx, `SELECT e.id,e.created,e.session_id,s.sensor_id,s.peer_ref,
      s.transport,e.seq,e.target,e.method,e.state,e.score,e.signals,COALESCE(r.decision,'') FROM events e JOIN sessions s
      ON s.id=e.session_id LEFT JOIN event_risk r ON r.event_id=e.id ORDER BY e.created DESC,e.id LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []map[string]any{}
	for rows.Next() {
		var id, sessionID, sensorID, peerRef, transport, target, method, state, signalsRaw, rawRisk string
		var created float64
		var seq, score int
		if err := rows.Scan(&id, &created, &sessionID, &sensorID, &peerRef, &transport, &seq, &target, &method, &state, &score, &signalsRaw, &rawRisk); err != nil {
			return nil, err
		}
		var signals []string
		if err := json.Unmarshal([]byte(signalsRaw), &signals); err != nil {
			return nil, err
		}
		decision, err := DecodeRisk(rawRisk)
		if err != nil {
			return nil, err
		}
		result = append(result, map[string]any{"permission_risk": decision, "id": id, "created": created, "session_id": sessionID,
			"sensor_id": sensorID, "peer_ref": peerRef, "transport": transport, "seq": seq,
			"target": target, "method": method, "state": state, "score": score, "signals": signals})
	}
	return result, rows.Err()
}

func (value *Store) Backup(ctx context.Context, destination string) error {
	if _, err := os.Lstat(destination); err == nil {
		return os.ErrExist
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	parent := filepath.Dir(destination)
	if err := privatefile.MkdirAll(parent); err != nil {
		return err
	}
	stage, err := privatefile.MkdirTemp(parent, ".backup-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	snapshot := filepath.Join(stage, "snapshot.db")
	if _, err := value.DB.ExecContext(ctx, "VACUUM INTO ?", filepath.ToSlash(snapshot)); err != nil {
		return err
	}
	if err := os.Chmod(snapshot, 0o600); err != nil {
		return err
	}
	// Publish only the finished snapshot and never replace a concurrent backup.
	return privatefile.Publish(snapshot, destination)
}

func SortUniqueStrings(values []string) []string {
	seen := map[string]bool{}
	result := []string{}
	for _, item := range values {
		if !seen[item] {
			seen[item] = true
			result = append(result, item)
		}
	}
	sort.Strings(result)
	return result
}
