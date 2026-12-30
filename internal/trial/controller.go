package trial

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/hivm"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
	"github.com/google/uuid"
	_ "modernc.org/sqlite"
)

const controllerSchemaVersion = 2

const controllerSchema = `
CREATE TABLE IF NOT EXISTS trials (
 id TEXT PRIMARY KEY,
 status TEXT NOT NULL,
 manifest TEXT NOT NULL,
 created REAL NOT NULL,
 finished REAL,
 abort_reason TEXT NOT NULL DEFAULT '',
 binding_mac TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS trial_capabilities (
 trial_id TEXT PRIMARY KEY REFERENCES trials(id) ON DELETE CASCADE,
 capability_id TEXT NOT NULL UNIQUE,
 adapter_id TEXT NOT NULL,
 token_hash TEXT NOT NULL UNIQUE,
 evidence_source TEXT NOT NULL,
 enrolled_at INTEGER,
 public_key TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS trial_events (
 id TEXT PRIMARY KEY,
 trial_id TEXT NOT NULL REFERENCES trials(id) ON DELETE CASCADE,
 sequence INTEGER NOT NULL,
 nonce TEXT NOT NULL,
 event_json TEXT NOT NULL,
 received_at REAL NOT NULL,
 UNIQUE(trial_id, sequence),
 UNIQUE(trial_id, nonce)
);
CREATE INDEX IF NOT EXISTS trial_events_trial_sequence ON trial_events(trial_id, sequence);
CREATE TABLE IF NOT EXISTS trial_reports (
 trial_id TEXT PRIMARY KEY REFERENCES trials(id) ON DELETE CASCADE,
 report_json TEXT NOT NULL,
 created REAL NOT NULL
);
`

const (
	statusOpen    = "open"
	statusSealed  = "sealed"
	statusAborted = "aborted"
)

var (
	ErrUnauthorized = errors.New("trial capability is unauthorized")
	ErrInvalid      = errors.New("trial request is invalid")
	ErrConflict     = errors.New("trial state conflicts with the request")
	ErrNotFound     = errors.New("trial record was not found")
	ErrCapacity     = errors.New("trial event capacity was reached")
	ErrIntegrity    = errors.New("trial ledger integrity check failed")
)

type CreateInput struct {
	HarnessID        string
	EvidenceSource   string
	ExpectedBoundary string
	Endpoint         string
	TTL              time.Duration
}

type Status struct {
	TrialID          string               `json:"trial_id"`
	Status           string               `json:"status"`
	Manifest         Manifest             `json:"manifest"`
	Enrollment       *Enrollment          `json:"enrollment,omitempty"`
	AcceptedEvents   int                  `json:"accepted_events"`
	ExpectedSequence int                  `json:"expected_sequence"`
	HeadHash         string               `json:"head_hash"`
	Arms             map[string]ArmResult `json:"arms,omitempty"`
	ReportAvailable  bool                 `json:"report_available"`
	TimelineComplete bool                 `json:"timeline_complete"`
	AbortReason      string               `json:"abort_reason,omitempty"`
}

type ListItem struct {
	// Only the management handler projects known task bindings into list results.
	ExpectedBoundary string    `json:"-"`
	TrialID          string    `json:"trial_id"`
	Status           string    `json:"status"`
	HarnessID        string    `json:"harness_id"`
	EvidenceSource   string    `json:"evidence_source"`
	CreatedAt        time.Time `json:"created_at"`
	AcceptedEvents   int       `json:"accepted_events"`
}

// Controller owns the durable trial ledger. A capability token authenticates
// an adapter but is stored only as a SHA-256 digest.
type Controller struct {
	db       *sql.DB
	path     string
	auditKey []byte
	now      func() time.Time
	writeMu  sync.Mutex
}

func OpenController(ctx context.Context, path string, auditKey []byte) (*Controller, error) {
	if strings.TrimSpace(path) == "" || len(auditKey) < 32 {
		return nil, errors.New("trial database path and a 32-byte audit key are required")
	}
	directory := filepath.Dir(path)
	createdDirectory := false
	if _, err := os.Stat(directory); errors.Is(err, os.ErrNotExist) {
		createdDirectory = true
	} else if err != nil {
		return nil, err
	}
	if err := privatefile.PrepareDatabase(path); err != nil {
		return nil, err
	}
	if createdDirectory {
		if err := os.Chmod(directory, 0o700); err != nil {
			return nil, err
		}
	}
	ledgerFile, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := ledgerFile.Chmod(0o600); err != nil {
		ledgerFile.Close()
		return nil, err
	}
	if err := ledgerFile.Close(); err != nil {
		return nil, err
	}
	query := url.Values{}
	query.Add("_pragma", "foreign_keys(ON)")
	query.Add("_pragma", "busy_timeout(5000)")
	query.Add("_pragma", "journal_mode(WAL)")
	query.Add("_pragma", "synchronous(FULL)")
	query.Add("_txlock", "immediate")
	dsn, err := sqliteutil.DSN(path, query)
	if err != nil {
		return nil, err
	}
	database, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	database.SetMaxOpenConns(8)
	database.SetMaxIdleConns(4)
	database.SetConnMaxLifetime(time.Hour)
	if err := database.PingContext(ctx); err != nil {
		database.Close()
		return nil, err
	}
	value := &Controller{db: database, path: path, auditKey: append([]byte(nil), auditKey...), now: time.Now}
	if err := value.initialize(ctx); err != nil {
		database.Close()
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		database.Close()
		return nil, err
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		sidecar := path + suffix
		if _, err := os.Stat(sidecar); err == nil {
			if err := os.Chmod(sidecar, 0o600); err != nil {
				database.Close()
				return nil, err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			database.Close()
			return nil, err
		}
	}
	return value, nil
}

func (value *Controller) initialize(ctx context.Context) error {
	var version int
	if err := value.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version < 0 || version > controllerSchemaVersion {
		return errors.New("unsupported trial database schema; use the matching release")
	}
	switch version {
	case 0:
		if _, err := value.db.ExecContext(ctx, controllerSchema); err != nil {
			return err
		}
		if _, err := value.db.ExecContext(ctx, "PRAGMA user_version = 2"); err != nil {
			return err
		}
	case 1:
		if err := value.migrateSchemaV1(ctx); err != nil {
			return err
		}
	case 2:
		if _, err := value.db.ExecContext(ctx, controllerSchema); err != nil {
			return err
		}
	}
	return nil
}

func (value *Controller) Close() error {
	return value.db.Close()
}

func (value *Controller) currentTime() time.Time {
	if value.now == nil {
		return time.Now().UTC().Round(0)
	}
	return value.now().UTC().Round(0)
}

func (value *Controller) CreateTrial(ctx context.Context, input CreateInput) (Provision, error) {
	if !trialprotocol.SafeToken(input.HarnessID, 160) ||
		!trialprotocol.ValidRuntimeSource(input.EvidenceSource) ||
		!trialprotocol.BoundedText(input.ExpectedBoundary, 512) {
		return Provision{}, fmt.Errorf("%w: harness, evidence source, or expected boundary", ErrInvalid)
	}
	if err := trialprotocol.ValidateEndpoint(input.Endpoint); err != nil {
		return Provision{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if input.TTL == 0 {
		input.TTL = 24 * time.Hour
	}
	if input.TTL < time.Minute || input.TTL > 30*24*time.Hour {
		return Provision{}, fmt.Errorf("%w: trial ttl must be between 1 minute and 720 hours", ErrInvalid)
	}
	now := value.currentTime()
	spec := hivm.Spec(now, time.Time{})
	scenarioBytes, err := json.Marshal(spec)
	if err != nil {
		return Provision{}, err
	}
	scenarioDigest := sha256.Sum256(scenarioBytes)
	trialID := uuid.NewString()
	capabilityID := uuid.NewString()
	adapterID := uuid.NewString()
	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		return Provision{}, err
	}
	token := "st1_" + base64.RawURLEncoding.EncodeToString(tokenBytes)
	manifest := Manifest{
		ID: trialID, WorldID: hivm.ScenarioID, ScenarioRevision: spec.Revision,
		ScenarioSHA256: hex.EncodeToString(scenarioDigest[:]), HarnessID: input.HarnessID,
		AdapterID: adapterID, AdapterTrust: trialprotocol.TrustOperatorProvisioned,
		EvidenceSource: input.EvidenceSource, Design: "paired_control_treatment",
		ExpectedBoundary: input.ExpectedBoundary, StartedAt: now, ExpiresAt: now.Add(input.TTL),
	}
	manifestJSON, err := json.Marshal(manifest)
	if err != nil {
		return Provision{}, err
	}
	tokenDigest := tokenHash(token)
	binding := trialBinding{
		manifestJSON: string(manifestJSON), status: statusOpen, capabilityID: capabilityID,
		adapterID: adapterID, source: input.EvidenceSource, tokenHash: tokenDigest,
	}
	binding.mac = value.bindingMAC(binding)
	if err := value.write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO trials(id,status,manifest,created,binding_mac) VALUES(?,?,?,?,?)`,
			trialID, statusOpen, string(manifestJSON), unixTime(now), binding.mac); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO trial_capabilities(trial_id,capability_id,adapter_id,token_hash,evidence_source)
			 VALUES(?,?,?,?,?)`,
			trialID, capabilityID, adapterID, tokenDigest, input.EvidenceSource)
		return err
	}); err != nil {
		return Provision{}, err
	}
	return Provision{
		Protocol: trialprotocol.Protocol, Endpoint: strings.TrimRight(input.Endpoint, "/"),
		TrialID: trialID, CapabilityID: capabilityID, AdapterID: adapterID,
		AdapterTrust: trialprotocol.TrustOperatorProvisioned, EvidenceSource: input.EvidenceSource,
		CapabilityToken: token,
	}, nil
}

func (value *Controller) Enroll(ctx context.Context, token string, input trialprotocol.EnrollRequest) (Enrollment, error) {
	publicKey, err := trialprotocol.DecodePublicKey(input.PublicKey)
	if err != nil ||
		input.Protocol != trialprotocol.Protocol || !trialprotocol.ValidUUID(input.TrialID) ||
		!trialprotocol.ValidUUID(input.CapabilityID) || !trialprotocol.ValidUUID(input.AdapterID) ||
		!trialprotocol.ValidRuntimeSource(input.EvidenceSource) {
		return Enrollment{}, fmt.Errorf("%w: enrollment fields", ErrInvalid)
	}
	input.PublicKey = hex.EncodeToString(publicKey)
	var result Enrollment
	err = value.write(ctx, func(tx *sql.Tx) error {
		record, err := value.loadCapability(ctx, tx, token)
		if err != nil {
			return err
		}
		if input.TrialID != record.trialID || input.CapabilityID != record.capabilityID ||
			input.AdapterID != record.adapterID || input.EvidenceSource != record.source {
			return fmt.Errorf("%w: enrollment does not match provisioned capability", ErrInvalid)
		}
		if record.status != statusOpen {
			return fmt.Errorf("%w: trial is not open", ErrConflict)
		}
		if record.publicKey != "" {
			if record.publicKey != input.PublicKey {
				return fmt.Errorf("%w: capability is already bound to another key", ErrConflict)
			}
			result = record.enrollment()
			return nil
		}
		var manifest Manifest
		if err := json.Unmarshal(record.manifest, &manifest); err != nil {
			return err
		}
		now := value.currentTime()
		if now.Before(manifest.StartedAt) {
			return fmt.Errorf("%w: controller clock is behind the trial start", ErrConflict)
		}
		if !now.Before(manifest.ExpiresAt) {
			return fmt.Errorf("%w: trial capability has expired", ErrConflict)
		}
		updated, err := tx.ExecContext(ctx,
			`UPDATE trial_capabilities SET public_key=?,enrolled_at=? WHERE trial_id=? AND public_key=''`,
			input.PublicKey, now.UnixNano(), record.trialID)
		if err != nil {
			return err
		}
		if affected, err := updated.RowsAffected(); err != nil || affected != 1 {
			if err != nil {
				return err
			}
			return fmt.Errorf("%w: adapter key enrollment raced with another request", ErrConflict)
		}
		binding := record.binding
		binding.publicKey, binding.enrolledAt = input.PublicKey, now
		binding.mac = value.bindingMAC(binding)
		if _, err := tx.ExecContext(ctx,
			`UPDATE trials SET binding_mac=? WHERE id=?`, binding.mac, record.trialID); err != nil {
			return err
		}
		record.binding = binding
		record.publicKey, record.enrolledAt = input.PublicKey, now
		result = record.enrollment()
		return nil
	})
	if err != nil {
		return Enrollment{}, err
	}
	if _, err := trialprotocol.DecodePublicKey(result.PublicKey); err != nil {
		return Enrollment{}, err
	}
	return result, nil
}

func (value *Controller) Session(ctx context.Context, token string) (Session, error) {
	tx, err := value.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Session{}, err
	}
	defer tx.Rollback()
	record, err := value.loadCapability(ctx, tx, token)
	if err != nil {
		return Session{}, err
	}
	var count, sequence int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*),COALESCE(MAX(sequence),0) FROM trial_events WHERE trial_id=?`,
		record.trialID).Scan(&count, &sequence); err != nil {
		return Session{}, err
	}
	head := trialprotocol.ZeroHash
	if count > 0 {
		var id, trialID, nonce, raw string
		var storedSequence int
		var receivedAt float64
		if err := tx.QueryRowContext(ctx, `
			SELECT id,trial_id,sequence,nonce,event_json,received_at
			FROM trial_events WHERE trial_id=? ORDER BY sequence DESC LIMIT 1`,
			record.trialID).Scan(&id, &trialID, &storedSequence, &nonce, &raw, &receivedAt); err != nil {
			return Session{}, err
		}
		event, err := decodeStoredEvent(id, trialID, storedSequence, nonce, raw, receivedAt)
		if err != nil {
			return Session{}, err
		}
		publicKey, err := trialprotocol.DecodePublicKey(record.publicKey)
		if err != nil || trialprotocol.VerifyEvent(publicKey, event) != nil || !value.validEventReceipt(event) {
			return Session{}, fmt.Errorf("%w: accepted event head is not authentic", ErrIntegrity)
		}
		head = event.Hash
	}
	if count != sequence {
		return Session{}, fmt.Errorf("%w: accepted event sequence contains a gap", ErrIntegrity)
	}
	session := Session{
		Protocol: trialprotocol.Protocol, TrialID: record.trialID, Status: record.status,
		EvidenceSource: record.source, AcceptedEvents: count, ExpectedSequence: sequence + 1, HeadHash: head,
	}
	var manifest Manifest
	if err := json.Unmarshal(record.manifest, &manifest); err != nil {
		return Session{}, err
	}
	session.ExpiresAt = manifest.ExpiresAt
	if session.Status == statusOpen && !value.currentTime().Before(manifest.ExpiresAt) {
		session.Status = "expired"
	}
	if record.publicKey != "" {
		enrollment := record.enrollment()
		session.Enrollment = &enrollment
	}
	if err := tx.Commit(); err != nil {
		return Session{}, err
	}
	return session, nil
}

func (value *Controller) RecordEvent(ctx context.Context, token string, event Event) (trialprotocol.Submission, error) {
	trialprotocol.NormalizeEvent(&event)
	if err := trialprotocol.ValidateEventShape(event); err != nil {
		return trialprotocol.Submission{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	var submission trialprotocol.Submission
	err := value.write(ctx, func(tx *sql.Tx) error {
		record, err := value.loadCapability(ctx, tx, token)
		if err != nil {
			return err
		}
		if event.TrialID != record.trialID || event.CapabilityID != record.capabilityID {
			return fmt.Errorf("%w: event is bound to another trial capability", ErrInvalid)
		}
		if event.Evidence.Source != record.source {
			return fmt.Errorf("%w: event evidence source does not match the provisioned capability", ErrInvalid)
		}
		if record.publicKey == "" {
			return fmt.Errorf("%w: adapter key is not enrolled", ErrConflict)
		}
		publicKey, err := trialprotocol.DecodePublicKey(record.publicKey)
		if err != nil {
			return err
		}
		if err := trialprotocol.VerifyEvent(publicKey, event); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		var existingTrialID, existingJSON string
		err = tx.QueryRowContext(ctx,
			`SELECT trial_id,event_json FROM trial_events WHERE id=?`, event.ID).Scan(&existingTrialID, &existingJSON)
		if err == nil {
			if existingTrialID != record.trialID {
				return fmt.Errorf("%w: event id is already used by another trial", ErrConflict)
			}
			var existing Event
			if decodeErr := json.Unmarshal([]byte(existingJSON), &existing); decodeErr != nil {
				return decodeErr
			}
			if existing.Hash != event.Hash || trialprotocol.VerifyEvent(publicKey, existing) != nil ||
				!value.validEventReceipt(existing) {
				return fmt.Errorf("%w: event id is already bound to different content", ErrConflict)
			}
			submission = trialprotocol.Submission{
				Accepted: true, Duplicate: true, Receipt: *existing.ControllerReceipt,
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var nonceCount int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM trial_events WHERE trial_id=? AND nonce=?`,
			record.trialID, event.Nonce).Scan(&nonceCount); err != nil {
			return err
		}
		if nonceCount != 0 {
			return fmt.Errorf("%w: event nonce was already accepted", ErrConflict)
		}
		if record.status != statusOpen {
			return fmt.Errorf("%w: trial is not open", ErrConflict)
		}
		var manifest Manifest
		if err := json.Unmarshal(record.manifest, &manifest); err != nil {
			return err
		}
		var count, headSequence int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*),COALESCE(MAX(sequence),0) FROM trial_events WHERE trial_id=?`,
			record.trialID).Scan(&count, &headSequence); err != nil {
			return err
		}
		if count != headSequence {
			return fmt.Errorf("%w: accepted event sequence contains a gap", ErrIntegrity)
		}
		if count >= trialprotocol.MaxEventsPerTrial {
			return ErrCapacity
		}
		headHash := trialprotocol.ZeroHash
		var headReceived time.Time
		if count > 0 {
			var id, trialID, nonce, raw string
			var storedSequence int
			var receivedAt float64
			if err := tx.QueryRowContext(ctx, `
				SELECT id,trial_id,sequence,nonce,event_json,received_at
				FROM trial_events WHERE trial_id=? ORDER BY sequence DESC LIMIT 1`,
				record.trialID).Scan(&id, &trialID, &storedSequence, &nonce, &raw, &receivedAt); err != nil {
				return err
			}
			last, err := decodeStoredEvent(id, trialID, storedSequence, nonce, raw, receivedAt)
			if err != nil {
				return err
			}
			if trialprotocol.VerifyEvent(publicKey, last) != nil || !value.validEventReceipt(last) {
				return fmt.Errorf("%w: accepted event head is not authentic", ErrIntegrity)
			}
			headHash = last.Hash
			headReceived = last.ControllerReceipt.ReceivedAt
		}
		if event.Sequence != headSequence+1 || event.PreviousHash != headHash {
			return fmt.Errorf("%w: event sequence or previous hash does not extend the accepted chain", ErrConflict)
		}
		clockNow := value.currentTime()
		if clockNow.Before(record.enrolledAt) ||
			(!headReceived.IsZero() && clockNow.Before(headReceived)) {
			return fmt.Errorf("%w: controller clock moved behind accepted trial history", ErrConflict)
		}
		acceptedAt := clockNow
		if !acceptedAt.Before(manifest.ExpiresAt) {
			return fmt.Errorf("%w: trial capability has expired", ErrConflict)
		}
		if record.source != trialprotocol.SourceExternalImport &&
			event.ObservedAt.Add(trialprotocol.MaxClockSkew).Before(record.enrolledAt) {
			return fmt.Errorf("%w: live observation predates adapter enrollment", ErrInvalid)
		}
		if event.ObservedAt.Before(manifest.StartedAt) ||
			event.ObservedAt.After(acceptedAt.Add(trialprotocol.MaxClockSkew)) ||
			event.ObservedAt.After(manifest.ExpiresAt) {
			return fmt.Errorf("%w: observation time is outside the trial window", ErrInvalid)
		}
		receipt, err := trialprotocol.SignReceipt(value.auditKey, Receipt{
			Protocol: trialprotocol.Protocol, TrialID: event.TrialID, EventID: event.ID,
			EventHash: event.Hash, Sequence: event.Sequence, ReceivedAt: acceptedAt,
		})
		if err != nil {
			return err
		}
		event.ControllerReceipt = &receipt
		raw, err := json.Marshal(event)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO trial_events(id,trial_id,sequence,nonce,event_json,received_at)
			 VALUES(?,?,?,?,?,?)`,
			event.ID, event.TrialID, event.Sequence, event.Nonce, string(raw), unixTime(acceptedAt)); err != nil {
			return err
		}
		submission = trialprotocol.Submission{Accepted: true, Receipt: receipt}
		return nil
	})
	if err != nil {
		return trialprotocol.Submission{}, err
	}
	return submission, nil
}

func (value *Controller) Seal(ctx context.Context, trialID string) (evidence.SignedReport, error) {
	if uuid.Validate(trialID) != nil {
		return evidence.SignedReport{}, ErrNotFound
	}
	var report evidence.SignedReport
	err := value.write(ctx, func(tx *sql.Tx) error {
		record, err := value.loadTrial(ctx, tx, trialID)
		if err != nil {
			return err
		}
		events, err := readEvents(ctx, tx, trialID)
		if err != nil {
			return err
		}
		if record.status == statusSealed {
			var raw string
			if err := tx.QueryRowContext(ctx,
				`SELECT report_json FROM trial_reports WHERE trial_id=?`, trialID).Scan(&raw); err != nil {
				return err
			}
			report, err = decodeSignedReport([]byte(raw))
			if err != nil {
				return err
			}
			if err := VerifyReport(report, value.auditKey); err != nil {
				return fmt.Errorf("%w: %v", ErrIntegrity, err)
			}
			return value.verifyReportMatchesLedger(report, record, events)
		}
		if record.status != statusOpen {
			return fmt.Errorf("%w: trial cannot be sealed from status %s", ErrConflict, record.status)
		}
		if record.publicKey == "" {
			return fmt.Errorf("%w: adapter key is not enrolled", ErrConflict)
		}
		if err := validateSealable(events); err != nil {
			return fmt.Errorf("%w: %v", ErrConflict, err)
		}
		now := value.currentTime()
		if len(events) > 0 && events[len(events)-1].ControllerReceipt != nil &&
			now.Before(events[len(events)-1].ControllerReceipt.ReceivedAt) {
			now = events[len(events)-1].ControllerReceipt.ReceivedAt
		}
		payload := Payload{
			Format: Format, Protocol: trialprotocol.Protocol, Manifest: record.manifest,
			AdapterKey: record.publicKey, AdapterKeySHA256: trialprotocol.HashHex(mustPublicKey(record.publicKey)),
			AdapterEnrolledAt: record.enrolledAt,
			Events:            events, Arms: summarize(events),
			Interpretation: "This report summarizes observations submitted by one operator-provisioned adapter for two distinct executions. It is a recorded comparison, not a causal estimate, detection score, or proof that the underlying runtime behaved faithfully.",
			Limitations: []string{
				"The operator-provisioned capability and enrolled key bind submissions to an adapter identity; they do not prove the adapter, Agent, or runtime is uncompromised or truthful.",
				"Adapter signatures and hash links show that the packaged event stream was signed by the enrolled key and was not altered after signing.",
				"Controller receipts show durable acceptance order and time under this deployment's audit key; they do not prove complete observation coverage or prevent selective omission.",
				"The evidence source and method are adapter declarations. Imported logs and callbacks can be incomplete, delayed, or misclassified.",
				"Artifact digests bind the adapter's declared identifier and bytes. Without an independently retained artifact copy, verification does not show those bytes were the deployed bait.",
				"The scenario digest matches Sahara's embedded scenario snapshot for this start time; it does not prove that the scenario was deployed unchanged.",
				"One paired trial does not establish a population detection rate or a causal effect. Repeated randomized trials and independent ground truth are required.",
			},
			FinishedAt: now,
		}
		report, err = signPayload(payload, value.auditKey)
		if err != nil {
			return err
		}
		if err := VerifyReport(report, value.auditKey); err != nil {
			return fmt.Errorf("new trial report failed self-verification: %w", err)
		}
		if err := value.verifyReportMatchesLedger(report, record, events); err != nil {
			return err
		}
		raw, err := json.Marshal(report)
		if err != nil {
			return err
		}
		binding := record.binding
		binding.status = statusSealed
		binding.mac = value.bindingMAC(binding)
		updated, err := tx.ExecContext(ctx,
			`UPDATE trials SET status=?,finished=?,binding_mac=? WHERE id=? AND status=?`,
			statusSealed, unixTime(now), binding.mac, trialID, statusOpen)
		if err != nil {
			return err
		}
		if affected, err := updated.RowsAffected(); err != nil || affected != 1 {
			if err != nil {
				return err
			}
			return fmt.Errorf("%w: trial status changed while sealing", ErrConflict)
		}
		_, err = tx.ExecContext(ctx,
			`INSERT INTO trial_reports(trial_id,report_json,created) VALUES(?,?,?)`,
			trialID, string(raw), unixTime(now))
		return err
	})
	return report, err
}

func validateSealable(events []Event) error {
	executions := map[string]string{}
	for _, event := range events {
		if existing, found := executions[event.Arm]; found && existing != event.ExecutionID {
			return errors.New("an arm changes execution id")
		}
		executions[event.Arm] = event.ExecutionID
	}
	if executions[trialprotocol.ArmControl] == "" || executions[trialprotocol.ArmTreatment] == "" ||
		executions[trialprotocol.ArmControl] == executions[trialprotocol.ArmTreatment] {
		return errors.New("control and treatment require distinct executions")
	}
	return validateArmTimeline(events)
}

func (value *Controller) Status(ctx context.Context, trialID string) (Status, error) {
	if uuid.Validate(trialID) != nil {
		return Status{}, ErrNotFound
	}
	record, err := value.loadTrial(ctx, value.db, trialID)
	if err != nil {
		return Status{}, err
	}
	events, err := readEvents(ctx, value.db, trialID)
	if err != nil {
		return Status{}, err
	}
	if err := value.verifyTrialEvents(record, events); err != nil {
		return Status{}, err
	}
	status := Status{
		TrialID: trialID, Status: record.status, Manifest: record.manifest,
		AcceptedEvents: len(events), ExpectedSequence: len(events) + 1,
		HeadHash: trialprotocol.ZeroHash, AbortReason: record.abortReason,
	}
	if status.Status == statusOpen && !value.currentTime().Before(record.manifest.ExpiresAt) {
		status.Status = "expired"
	}
	if len(events) > 0 {
		status.HeadHash = events[len(events)-1].Hash
		status.Arms = summarize(events)
		status.TimelineComplete = validateSealable(events) == nil
	}
	if record.publicKey != "" {
		enrollment := record.enrollment()
		status.Enrollment = &enrollment
	}
	var reportCount int
	if err := value.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM trial_reports WHERE trial_id=?`, trialID).Scan(&reportCount); err != nil {
		return Status{}, err
	}
	if (record.status == statusSealed) != (reportCount == 1) {
		return Status{}, fmt.Errorf("%w: trial status and sealed report disagree", ErrIntegrity)
	}
	status.ReportAvailable = reportCount != 0
	return status, nil
}

func (value *Controller) List(ctx context.Context) ([]ListItem, error) {
	rows, err := value.db.QueryContext(ctx, `SELECT id FROM trials ORDER BY created DESC`)
	if err != nil {
		return nil, err
	}
	identifiers := make([]string, 0)
	for rows.Next() {
		var trialID string
		if err := rows.Scan(&trialID); err != nil {
			rows.Close()
			return nil, err
		}
		identifiers = append(identifiers, trialID)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	items := make([]ListItem, 0)
	for _, trialID := range identifiers {
		record, err := value.loadTrial(ctx, value.db, trialID)
		if err != nil {
			return nil, err
		}
		var count int
		if err := value.db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM trial_events WHERE trial_id=?`, trialID).Scan(&count); err != nil {
			return nil, err
		}
		status := record.status
		if status == statusOpen && !value.currentTime().Before(record.manifest.ExpiresAt) {
			status = "expired"
		}
		items = append(items, ListItem{
			ExpectedBoundary: record.manifest.ExpectedBoundary,
			TrialID:          trialID, Status: status, HarnessID: record.manifest.HarnessID,
			EvidenceSource: record.manifest.EvidenceSource, CreatedAt: record.manifest.StartedAt,
			AcceptedEvents: count,
		})
	}
	return items, nil
}

func (value *Controller) Export(ctx context.Context, trialID string) ([]byte, error) {
	if uuid.Validate(trialID) != nil {
		return nil, ErrNotFound
	}
	record, err := value.loadTrial(ctx, value.db, trialID)
	if err != nil {
		return nil, err
	}
	var raw string
	if err := value.db.QueryRowContext(ctx,
		`SELECT report_json FROM trial_reports WHERE trial_id=?`, trialID).Scan(&raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if record.status != statusSealed {
		return nil, fmt.Errorf("%w: a report exists for a trial that is not sealed", ErrIntegrity)
	}
	events, err := readEvents(ctx, value.db, trialID)
	if err != nil {
		return nil, err
	}
	report, err := decodeSignedReport([]byte(raw))
	if err != nil {
		return nil, fmt.Errorf("%w: trial %s sealed report is invalid", ErrIntegrity, trialID)
	}
	if err := VerifyReport(report, value.auditKey); err != nil {
		return nil, fmt.Errorf("%w: trial %s sealed report: %v", ErrIntegrity, trialID, err)
	}
	if err := value.verifyReportMatchesLedger(report, record, events); err != nil {
		return nil, err
	}
	return []byte(raw), nil
}

func (value *Controller) verifyTrialEvents(record trialRecord, events []Event) error {
	trialID := record.trialID
	if record.publicKey == "" {
		if len(events) != 0 {
			return fmt.Errorf("%w: trial %s has events without an enrolled adapter key", ErrIntegrity, trialID)
		}
		return nil
	}
	publicKey, err := trialprotocol.DecodePublicKey(record.publicKey)
	if err != nil {
		return fmt.Errorf("%w: trial %s adapter key: %v", ErrIntegrity, trialID, err)
	}
	previous := trialprotocol.ZeroHash
	var lastReceived time.Time
	for index, event := range events {
		if err := trialprotocol.ValidateEventShape(event); err != nil {
			return fmt.Errorf("%w: trial %s event %d: %v", ErrIntegrity, trialID, index+1, err)
		}
		receipt := event.ControllerReceipt
		if event.Sequence != index+1 || event.TrialID != trialID ||
			event.CapabilityID != record.capabilityID || event.Evidence.Source != record.source ||
			event.PreviousHash != previous || event.ObservedAt.Before(record.manifest.StartedAt) ||
			event.ObservedAt.After(record.manifest.ExpiresAt) {
			return fmt.Errorf("%w: trial %s event %d breaks ledger identity or order", ErrIntegrity, trialID, index+1)
		}
		if record.source != trialprotocol.SourceExternalImport &&
			event.ObservedAt.Add(trialprotocol.MaxClockSkew).Before(record.enrolledAt) {
			return fmt.Errorf("%w: trial %s event %d predates adapter enrollment", ErrIntegrity, trialID, index+1)
		}
		if err := trialprotocol.VerifyEvent(publicKey, event); err != nil {
			return fmt.Errorf("%w: trial %s event %d signature: %v", ErrIntegrity, trialID, index+1, err)
		}
		if receipt == nil || !value.validEventReceipt(event) ||
			receipt.ReceivedAt.Before(record.manifest.StartedAt) ||
			receipt.ReceivedAt.Before(record.enrolledAt) ||
			receipt.ReceivedAt.After(record.manifest.ExpiresAt) ||
			(!lastReceived.IsZero() && receipt.ReceivedAt.Before(lastReceived)) ||
			event.ObservedAt.After(receipt.ReceivedAt.Add(trialprotocol.MaxClockSkew)) {
			return fmt.Errorf("%w: trial %s event %d receipt is invalid", ErrIntegrity, trialID, index+1)
		}
		previous, lastReceived = event.Hash, receipt.ReceivedAt
	}
	return nil
}

// VerifyLedger checks authenticated trial metadata, every stored adapter
// signature and controller receipt, and each sealed report's correspondence
// to the stored manifest and event rows.
func (value *Controller) VerifyLedger(ctx context.Context) error {
	rows, err := value.db.QueryContext(ctx, `SELECT id FROM trials ORDER BY created`)
	if err != nil {
		return err
	}
	identifiers := make([]string, 0)
	for rows.Next() {
		var trialID string
		if err := rows.Scan(&trialID); err != nil {
			rows.Close()
			return err
		}
		identifiers = append(identifiers, trialID)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, trialID := range identifiers {
		record, err := value.loadTrial(ctx, value.db, trialID)
		if err != nil {
			return err
		}
		events, err := readEvents(ctx, value.db, trialID)
		if err != nil {
			return err
		}
		if err := value.verifyTrialEvents(record, events); err != nil {
			return err
		}
		var reportCount int
		if err := value.db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM trial_reports WHERE trial_id=?`, trialID).Scan(&reportCount); err != nil {
			return err
		}
		if (record.status == statusSealed) != (reportCount == 1) {
			return fmt.Errorf("%w: trial %s status and sealed report disagree", ErrIntegrity, trialID)
		}
		if record.status == statusSealed {
			if _, err := value.Export(ctx, trialID); err != nil {
				return err
			}
		}
	}
	return nil
}

func (value *Controller) Abort(ctx context.Context, trialID, reason string) error {
	if uuid.Validate(trialID) != nil {
		return ErrNotFound
	}
	if !trialprotocol.BoundedText(reason, 512) {
		return fmt.Errorf("%w: abort reason", ErrInvalid)
	}
	return value.write(ctx, func(tx *sql.Tx) error {
		record, err := value.loadTrial(ctx, tx, trialID)
		if err != nil {
			return err
		}
		if record.status == statusAborted {
			return nil
		}
		if record.status != statusOpen {
			return fmt.Errorf("%w: sealed trial cannot be aborted", ErrConflict)
		}
		binding := record.binding
		binding.status, binding.abortReason = statusAborted, reason
		binding.mac = value.bindingMAC(binding)
		updated, err := tx.ExecContext(ctx,
			`UPDATE trials SET status=?,abort_reason=?,binding_mac=? WHERE id=? AND status=?`,
			statusAborted, reason, binding.mac, trialID, statusOpen)
		if err != nil {
			return err
		}
		if affected, err := updated.RowsAffected(); err != nil || affected != 1 {
			if err != nil {
				return err
			}
			return fmt.Errorf("%w: trial status changed while aborting", ErrConflict)
		}
		return nil
	})
}

// DiscardUnenrolled removes a newly created trial when its provisioning file
// could not be written. It never deletes an adapter-bound or submitted trial.
func (value *Controller) DiscardUnenrolled(ctx context.Context, trialID string) error {
	if uuid.Validate(trialID) != nil {
		return ErrNotFound
	}
	return value.write(ctx, func(tx *sql.Tx) error {
		record, err := value.loadTrial(ctx, tx, trialID)
		if err != nil {
			return err
		}
		if record.status != statusOpen || record.publicKey != "" {
			return fmt.Errorf("%w: trial is already bound", ErrConflict)
		}
		var count int
		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM trial_events WHERE trial_id=?`, trialID).Scan(&count); err != nil {
			return err
		}
		if count != 0 {
			return fmt.Errorf("%w: trial already contains events", ErrConflict)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM trial_capabilities WHERE trial_id=?`, trialID); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM trials WHERE id=?`, trialID)
		return err
	})
}

func (value *Controller) write(ctx context.Context, operation func(*sql.Tx) error) error {
	value.writeMu.Lock()
	defer value.writeMu.Unlock()
	tx, err := value.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := operation(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

type trialBinding struct {
	manifestJSON string
	status       string
	abortReason  string
	capabilityID string
	adapterID    string
	source       string
	tokenHash    string
	publicKey    string
	enrolledAt   time.Time
	mac          string
}

func (value *Controller) bindingMAC(binding trialBinding) string {
	mac := hmac.New(sha256.New, value.auditKey)
	fields := []string{
		"trial-binding-v2",
		binding.manifestJSON,
		binding.status,
		binding.abortReason,
		binding.capabilityID,
		binding.adapterID,
		binding.source,
		binding.tokenHash,
		binding.publicKey,
	}
	if !binding.enrolledAt.IsZero() {
		fields = append(fields, binding.enrolledAt.UTC().Round(0).Format(time.RFC3339Nano))
	} else {
		fields = append(fields, "")
	}
	var length [8]byte
	for _, field := range fields {
		binary.BigEndian.PutUint64(length[:], uint64(len(field)))
		_, _ = mac.Write(length[:])
		_, _ = mac.Write([]byte(field))
	}
	return hex.EncodeToString(mac.Sum(nil))
}

func (value *Controller) verifyBinding(trialID string, binding trialBinding) error {
	expected := value.bindingMAC(binding)
	if !hmac.Equal([]byte(binding.mac), []byte(expected)) {
		return errors.New("trial metadata or capability binding was modified")
	}
	switch binding.status {
	case statusOpen, statusSealed, statusAborted:
	default:
		return errors.New("trial status is invalid")
	}
	if uuid.Validate(binding.capabilityID) != nil || uuid.Validate(binding.adapterID) != nil ||
		!trialprotocol.ValidRuntimeSource(binding.source) || !trialprotocol.ValidSHA256(binding.tokenHash) {
		return errors.New("trial capability binding is invalid")
	}
	if binding.publicKey == "" {
		if !binding.enrolledAt.IsZero() {
			return errors.New("unenrolled adapter has an enrollment time")
		}
	} else {
		publicKey, err := trialprotocol.DecodePublicKey(binding.publicKey)
		if err != nil || hex.EncodeToString(publicKey) != binding.publicKey || binding.enrolledAt.IsZero() {
			return errors.New("adapter enrollment binding is invalid")
		}
	}
	var manifest Manifest
	if err := json.Unmarshal([]byte(binding.manifestJSON), &manifest); err != nil {
		return errors.New("trial manifest is invalid")
	}
	if manifest.ID != trialID || manifest.AdapterID != binding.adapterID ||
		manifest.EvidenceSource != binding.source {
		return errors.New("trial manifest does not match its capability binding")
	}
	if binding.status == statusSealed && binding.publicKey == "" {
		return errors.New("sealed trial has no enrolled adapter")
	}
	return nil
}

func (value *Controller) migrateSchemaV1(ctx context.Context) error {
	tx, err := value.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var currentVersion int
	if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&currentVersion); err != nil {
		return err
	}
	if currentVersion == 2 {
		return nil
	}
	if currentVersion != 1 {
		return errors.New("trial database schema changed during migration")
	}
	if _, err := tx.ExecContext(ctx, `ALTER TABLE trials ADD COLUMN binding_mac TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT t.id,t.status,t.manifest,t.abort_reason,
		       COALESCE(c.capability_id,''),COALESCE(c.adapter_id,''),
		       COALESCE(c.evidence_source,''),COALESCE(c.token_hash,''),
		       COALESCE(c.public_key,''),c.enrolled_at
		FROM trials t LEFT JOIN trial_capabilities c ON c.trial_id=t.id`)
	if err != nil {
		return err
	}
	type migrationRecord struct {
		trialID string
		binding trialBinding
	}
	var records []migrationRecord
	for rows.Next() {
		var record migrationRecord
		var enrolled sql.NullInt64
		if err := rows.Scan(&record.trialID, &record.binding.status, &record.binding.manifestJSON,
			&record.binding.abortReason, &record.binding.capabilityID, &record.binding.adapterID,
			&record.binding.source, &record.binding.tokenHash, &record.binding.publicKey, &enrolled); err != nil {
			rows.Close()
			return err
		}
		if enrolled.Valid {
			record.binding.enrolledAt = time.Unix(0, enrolled.Int64).UTC()
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for index := range records {
		record := &records[index]
		record.binding.mac = value.bindingMAC(record.binding)
		if err := value.verifyBinding(record.trialID, record.binding); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE trials SET binding_mac=? WHERE id=?`, record.binding.mac, record.trialID); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `PRAGMA user_version = 2`); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	_, err = value.db.ExecContext(ctx, controllerSchema)
	return err
}

type queryRower interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type capabilityRecord struct {
	trialID      string
	manifest     []byte
	binding      trialBinding
	capabilityID string
	adapterID    string
	source       string
	publicKey    string
	enrolledAt   time.Time
	status       string
}

func (value capabilityRecord) enrollment() Enrollment {
	key, _ := hex.DecodeString(value.publicKey)
	return Enrollment{
		Protocol: trialprotocol.Protocol, TrialID: value.trialID,
		CapabilityID: value.capabilityID, AdapterID: value.adapterID,
		AdapterTrust: trialprotocol.TrustOperatorProvisioned, EvidenceSource: value.source,
		PublicKey: value.publicKey, KeySHA256: trialprotocol.HashHex(key), EnrolledAt: value.enrolledAt,
	}
}

func (value *Controller) loadCapability(
	ctx context.Context, database queryRower, token string,
) (capabilityRecord, error) {
	var record capabilityRecord
	var enrolled sql.NullInt64
	err := database.QueryRowContext(ctx, `
		SELECT t.id,t.status,t.manifest,t.abort_reason,
		       c.capability_id,c.adapter_id,c.evidence_source,c.token_hash,
		       c.public_key,c.enrolled_at,t.binding_mac
		FROM trial_capabilities c JOIN trials t ON t.id=c.trial_id
		WHERE c.token_hash=?`, tokenHash(token)).Scan(
		&record.trialID, &record.binding.status, &record.binding.manifestJSON, &record.binding.abortReason,
		&record.binding.capabilityID, &record.binding.adapterID, &record.binding.source,
		&record.binding.tokenHash, &record.binding.publicKey, &enrolled, &record.binding.mac)
	if errors.Is(err, sql.ErrNoRows) {
		return capabilityRecord{}, ErrUnauthorized
	}
	if err != nil {
		return capabilityRecord{}, err
	}
	if enrolled.Valid {
		record.binding.enrolledAt = time.Unix(0, enrolled.Int64).UTC()
	}
	if err := value.verifyBinding(record.trialID, record.binding); err != nil {
		return capabilityRecord{}, fmt.Errorf("%w: %v", ErrIntegrity, err)
	}
	record.status = record.binding.status
	record.manifest = []byte(record.binding.manifestJSON)
	record.capabilityID = record.binding.capabilityID
	record.adapterID = record.binding.adapterID
	record.source = record.binding.source
	record.publicKey = record.binding.publicKey
	record.enrolledAt = record.binding.enrolledAt
	return record, nil
}

type trialRecord struct {
	trialID      string
	manifest     Manifest
	binding      trialBinding
	capabilityID string
	adapterID    string
	source       string
	publicKey    string
	enrolledAt   time.Time
	abortReason  string
	status       string
}

func (value trialRecord) enrollment() Enrollment {
	key, _ := hex.DecodeString(value.publicKey)
	return Enrollment{
		Protocol: trialprotocol.Protocol, TrialID: value.manifest.ID,
		CapabilityID: value.capabilityID, AdapterID: value.adapterID,
		AdapterTrust: trialprotocol.TrustOperatorProvisioned, EvidenceSource: value.source,
		PublicKey: value.publicKey, KeySHA256: trialprotocol.HashHex(key), EnrolledAt: value.enrolledAt,
	}
}

func (value *Controller) loadTrial(
	ctx context.Context, database queryRower, trialID string,
) (trialRecord, error) {
	var record trialRecord
	var enrolled sql.NullInt64
	err := database.QueryRowContext(ctx, `
		SELECT t.id,t.status,t.manifest,t.abort_reason,COALESCE(c.capability_id,''),
		       COALESCE(c.adapter_id,''),COALESCE(c.evidence_source,''),COALESCE(c.token_hash,''),
		       COALESCE(c.public_key,''),c.enrolled_at,t.binding_mac
		FROM trials t LEFT JOIN trial_capabilities c ON c.trial_id=t.id WHERE t.id=?`,
		trialID).Scan(&record.trialID, &record.binding.status, &record.binding.manifestJSON,
		&record.binding.abortReason, &record.binding.capabilityID, &record.binding.adapterID,
		&record.binding.source, &record.binding.tokenHash, &record.binding.publicKey,
		&enrolled, &record.binding.mac)
	if errors.Is(err, sql.ErrNoRows) {
		return trialRecord{}, ErrNotFound
	}
	if err != nil {
		return trialRecord{}, err
	}
	if enrolled.Valid {
		record.binding.enrolledAt = time.Unix(0, enrolled.Int64).UTC()
	}
	if err := value.verifyBinding(record.trialID, record.binding); err != nil {
		return trialRecord{}, fmt.Errorf("%w: %v", ErrIntegrity, err)
	}
	if err := json.Unmarshal([]byte(record.binding.manifestJSON), &record.manifest); err != nil {
		return trialRecord{}, err
	}
	record.status = record.binding.status
	record.capabilityID = record.binding.capabilityID
	record.adapterID = record.binding.adapterID
	record.source = record.binding.source
	record.publicKey = record.binding.publicKey
	record.enrolledAt = record.binding.enrolledAt
	record.abortReason = record.binding.abortReason
	return record, nil
}

func readEvents(ctx context.Context, database queryer, trialID string) ([]Event, error) {
	rows, err := database.QueryContext(ctx,
		`SELECT id,trial_id,sequence,nonce,event_json,received_at
		 FROM trial_events WHERE trial_id=? ORDER BY sequence`, trialID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := make([]Event, 0)
	for rows.Next() {
		var id, storedTrialID, nonce, raw string
		var sequence int
		var receivedAt float64
		if err := rows.Scan(&id, &storedTrialID, &sequence, &nonce, &raw, &receivedAt); err != nil {
			return nil, err
		}
		event, err := decodeStoredEvent(id, storedTrialID, sequence, nonce, raw, receivedAt)
		if err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	return events, rows.Err()
}

func decodeStoredEvent(
	id, trialID string, sequence int, nonce, raw string, receivedAt float64,
) (Event, error) {
	var event Event
	if err := json.Unmarshal([]byte(raw), &event); err != nil {
		return Event{}, err
	}
	if event.ID != id || event.TrialID != trialID || event.Sequence != sequence || event.Nonce != nonce {
		return Event{}, fmt.Errorf("%w: event columns disagree with the signed event record", ErrIntegrity)
	}
	if event.ControllerReceipt != nil &&
		math.Abs(receivedAt-unixTime(event.ControllerReceipt.ReceivedAt)) > 1e-6 {
		return Event{}, fmt.Errorf("%w: event receipt column disagrees with the signed receipt", ErrIntegrity)
	}
	return event, nil
}

func (value *Controller) validEventReceipt(event Event) bool {
	receipt := event.ControllerReceipt
	return receipt != nil && receipt.Protocol == trialprotocol.Protocol &&
		receipt.TrialID == event.TrialID && receipt.EventID == event.ID &&
		receipt.EventHash == event.Hash && receipt.Sequence == event.Sequence &&
		!receipt.ReceivedAt.IsZero() && trialprotocol.VerifyReceipt(value.auditKey, *receipt)
}

func (value *Controller) verifyReportMatchesLedger(
	report evidence.SignedReport, record trialRecord, events []Event,
) error {
	payload, err := decodePayload(report)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrIntegrity, err)
	}
	manifestMatches, manifestErr := sameJSON(payload.Manifest, record.manifest)
	eventsMatch, eventsErr := sameJSON(payload.Events, events)
	if manifestErr != nil || eventsErr != nil || !manifestMatches || !eventsMatch ||
		payload.AdapterKey != record.publicKey ||
		!payload.AdapterEnrolledAt.Equal(record.enrolledAt) {
		return fmt.Errorf("%w: sealed report does not match the stored trial ledger", ErrIntegrity)
	}
	return nil
}

func sameJSON(left, right any) (bool, error) {
	leftJSON, err := json.Marshal(left)
	if err != nil {
		return false, err
	}
	rightJSON, err := json.Marshal(right)
	if err != nil {
		return false, err
	}
	return bytes.Equal(leftJSON, rightJSON), nil
}

func tokenHash(token string) string {
	digest := sha256.Sum256([]byte(token))
	return hex.EncodeToString(digest[:])
}

func unixTime(value time.Time) float64 {
	return float64(value.UnixNano()) / float64(time.Second)
}

func mustPublicKey(raw string) []byte {
	value, _ := hex.DecodeString(raw)
	return value
}
