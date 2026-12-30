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
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/operator"
)

// Persist a fixed window so status checks after restart use the original
// expiry, even if the model timeout changed. Keep the original 30s window
// valid for existing receipts and for calls with a short deadline.
const (
	manualReviewShort   = 30 * time.Second
	manualReviewDefault = config.DefaultReviewTimeout + 10*time.Second
	manualReviewMax     = config.MaxReviewTimeout + 10*time.Second
)

func manualReviewLifetime(timeout time.Duration) time.Duration {
	switch {
	case timeout <= manualReviewShort-10*time.Second:
		return manualReviewShort
	case timeout <= config.DefaultReviewTimeout:
		return manualReviewDefault
	default:
		return manualReviewMax
	}
}

var ErrManualReviewRequestConflict = errors.New("manual review request is unavailable for this authorization")

// ManualReviewRequest is constructed at the authenticated control boundary.
// Only its opaque identifier and commitments enter the review-state audit.
type ManualReviewRequest struct {
	ModelTimeout    time.Duration `json:"-"`
	ID, Session     string
	AccountRevision int
	ScopeSHA256     string
}

type manualReviewExecutionKey struct{}
type manualReviewExecution struct {
	Request   ManualReviewRequest
	Admission func(context.Context) error
}

// WithManualReviewExecution is installed by the authenticated control entry
// only for a directly confirmed request. Settlement retains this context even
// if a later cancellation or revocation precludes returning a report.
func WithManualReviewExecution(ctx context.Context, request ManualReviewRequest, admission func(context.Context) error) context.Context {
	return context.WithValue(ctx, manualReviewExecutionKey{}, manualReviewExecution{request, admission})
}

type ManualReviewRequestStatus struct {
	ID               string `json:"request_id"`
	Session          string `json:"session_id"`
	State            string `json:"state"`
	RuleVersion      int    `json:"rule_version"`
	MaterialSHA256   string `json:"source_material_sha256"`
	AdvisoriesSHA256 string `json:"advisories_sha256"`
	ResultSHA256     string `json:"result_sha256,omitempty"`
	StartedMS        int64  `json:"started_ms"`
	ExpiresMS        int64  `json:"expires_ms"`
	AuditID          int64  `json:"audit_id"`
	AuditHash        string `json:"audit_hash"`
}

type manualReviewRequestAudit struct {
	ID               string `json:"request_id"`
	Version          int    `json:"request_version"`
	Session          string `json:"session_id"`
	Owner            string `json:"owner_ref"`
	State            string `json:"state"`
	Rule             int    `json:"rule"`
	MaterialSHA256   string `json:"source_material_sha256"`
	AdvisoriesSHA256 string `json:"advisories_sha256"`
	ResultSHA256     string `json:"result_sha256"`
	StartedMS        int64  `json:"started_ms"`
	ExpiresMS        int64  `json:"expires_ms"`
	StartHash        string `json:"request_started_audit_sha256"`
}

type manualReviewRequestRecord struct {
	ManualReviewRequestStatus
	StartHash string
}

func (s *Store) manualReviewRequestOwner(ctx context.Context, request ManualReviewRequest) (string, error) {
	actor, ok := ctx.Value(actorKey{}).(auditActor)
	named := strings.HasPrefix(actor.ID, "operator:") && actor.Role == operator.Administrator && actor.Reference != "" && request.AccountRevision > 0
	legacy := actor.ID == "legacy:admin" && actor.Role == "admin" && request.AccountRevision == 0
	if !ok || !named && !legacy || !validModelCallID(request.ID) || !validModelCallID(request.Session) || !reviewExchangeDigest.MatchString(request.ScopeSHA256) {
		return "", ErrManualReviewRequestConflict
	}
	raw, err := canonical.Marshal(map[string]any{"actor": actor.ID, "role": actor.Role, "revision": request.AccountRevision, "scope_sha256": request.ScopeSHA256})
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, s.AuditKey)
	mac.Write([]byte("sahara/manual-review-request-owner/v1\x00"))
	mac.Write(raw)
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func readManualReviewRequest(ctx context.Context, tx *sql.Tx, request ManualReviewRequest, owner string) (manualReviewRequestRecord, bool, error) {
	var record manualReviewRequestRecord
	rows, err := tx.QueryContext(ctx, `SELECT id,hash,action,detail FROM audit WHERE action IN ('manual_review_started','manual_review_ended','session_reviewed') AND CASE WHEN json_valid(detail) THEN json_extract(detail,'$.request_id') END=? ORDER BY id LIMIT 3`, request.ID)
	if err != nil {
		return record, false, err
	}
	defer rows.Close()
	var count int
	for rows.Next() {
		count++
		var id int64
		var hash, action, raw string
		var detail manualReviewRequestAudit
		if err := rows.Scan(&id, &hash, &action, &raw); err != nil {
			return record, false, err
		}
		if json.Unmarshal([]byte(raw), &detail) != nil || detail.Version != 1 || detail.ID != request.ID || !reviewExchangeDigest.MatchString(hash) {
			return record, false, ErrManualReviewIntegrity
		}
		if count == 1 {
			window := detail.ExpiresMS - detail.StartedMS
			if action != "manual_review_started" || detail.State != "pending" || !reviewExchangeDigest.MatchString(detail.Owner) ||
				!reviewExchangeDigest.MatchString(detail.MaterialSHA256) || !reviewExchangeDigest.MatchString(detail.AdvisoriesSHA256) ||
				!validModelCallID(detail.Session) || detail.Rule < 0 || detail.StartedMS <= 0 || (window != manualReviewShort.Milliseconds() && window != manualReviewDefault.Milliseconds() && window != manualReviewMax.Milliseconds()) {
				return record, false, ErrManualReviewIntegrity
			}
			if detail.Session != request.Session || detail.Owner != owner {
				return record, false, ErrManualReviewRequestConflict
			}
			record = manualReviewRequestRecord{StartHash: hash, ManualReviewRequestStatus: ManualReviewRequestStatus{
				ID: request.ID, Session: request.Session, State: "pending", RuleVersion: detail.Rule,
				MaterialSHA256: detail.MaterialSHA256, AdvisoriesSHA256: detail.AdvisoriesSHA256,
				StartedMS: detail.StartedMS, ExpiresMS: detail.ExpiresMS, AuditID: id, AuditHash: hash}}
			continue
		}
		if count != 2 || detail.Session != record.Session || detail.StartHash != record.StartHash || detail.Rule != record.RuleVersion {
			return record, false, ErrManualReviewIntegrity
		}
		switch action {
		case "session_reviewed":
			if detail.MaterialSHA256 != record.MaterialSHA256 || detail.AdvisoriesSHA256 != record.AdvisoriesSHA256 || !reviewExchangeDigest.MatchString(detail.ResultSHA256) {
				return record, false, ErrManualReviewIntegrity
			}
			record.State, record.ResultSHA256 = "completed", detail.ResultSHA256
		case "manual_review_ended":
			if detail.State != "cancelled" && detail.State != "failed" && detail.State != "interrupted" && detail.State != "superseded" {
				return record, false, ErrManualReviewIntegrity
			}
			record.State = detail.State
		default:
			return record, false, ErrManualReviewIntegrity
		}
		record.AuditID, record.AuditHash = id, hash
	}
	return record, count != 0, rows.Err()
}

func (s *Store) verifyManualReviewRequestAudit(ctx context.Context, tx *sql.Tx) error {
	valid, err := s.VerifyAuditTransaction(ctx, tx)
	if err != nil {
		return err
	}
	if !valid {
		return ErrManualReviewIntegrity
	}
	return nil
}

func (s *Store) endManualReviewRequestTx(ctx context.Context, tx *sql.Tx, record manualReviewRequestRecord, state string) (manualReviewRequestRecord, error) {
	if record.State != "pending" {
		return record, nil
	}
	if err := s.Audit(ctx, tx, "manual_review_ended", map[string]any{"request_id": record.ID, "request_version": 1, "session_id": record.Session, "rule": record.RuleVersion, "state": state, "request_started_audit_sha256": record.StartHash}); err != nil {
		return record, err
	}
	record.State = state
	err := tx.QueryRowContext(ctx, `SELECT id,hash FROM audit ORDER BY id DESC LIMIT 1`).Scan(&record.AuditID, &record.AuditHash)
	return record, err
}

func (s *Store) pendingManualReviewState(ctx context.Context, tx *sql.Tx, record manualReviewRequestRecord) (manualReviewRequestRecord, error) {
	if record.State != "pending" {
		return record, nil
	}
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='review_rules')`).Scan(&exists); err != nil {
		return record, err
	}
	version := 0
	if exists {
		if err := tx.QueryRowContext(ctx, `SELECT version FROM review_rules WHERE id=1`).Scan(&version); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return record, err
		}
	}
	if version != record.RuleVersion {
		return s.endManualReviewRequestTx(ctx, tx, record, "superseded")
	}
	if time.Now().UTC().UnixMilli() >= record.ExpiresMS {
		return s.endManualReviewRequestTx(ctx, tx, record, "interrupted")
	}
	return record, nil
}

// ReadManualReviewRequest admits only the same currently authenticated owner.
// An expired or superseded confirmation becomes terminal without replaying it.
func (s *Store) ReadManualReviewRequest(ctx context.Context, request ManualReviewRequest, admission func(context.Context) error) (ManualReviewRequestStatus, bool, error) {
	owner, err := s.manualReviewRequestOwner(ctx, request)
	if err != nil {
		return ManualReviewRequestStatus{}, false, err
	}
	var status ManualReviewRequestStatus
	var found bool
	err = s.Write(ctx, func(tx *sql.Tx) error {
		if admission != nil {
			if err := admission(ctx); err != nil {
				return err
			}
		}
		record, ok, err := readManualReviewRequest(ctx, tx, request, owner)
		if err != nil || !ok {
			return err
		}
		if err := s.verifyManualReviewRequestAudit(ctx, tx); err != nil {
			return err
		}
		record, err = s.pendingManualReviewState(ctx, tx, record)
		if err != nil {
			return err
		}
		if err := s.Audit(ctx, tx, "manual_review_status_read", map[string]any{"request_id": request.ID, "state": record.State, "state_audit_sha256": record.AuditHash}); err != nil {
			return err
		}
		status, found = record.ManualReviewRequestStatus, true
		return nil
	})
	return status, found && err == nil, err
}

// BeginManualReviewRequest binds the original redacted materials before a
// provider call is permitted. An existing confirmation has no new execution
// authority, regardless of its recorded outcome.
func (s *Store) BeginManualReviewRequest(ctx context.Context, request ManualReviewRequest, version int, source, feed []byte, readEvidence ManualReviewEvidenceReader, admission func(context.Context) error) (ManualReviewRequestStatus, bool, error) {
	owner, err := s.manualReviewRequestOwner(ctx, request)
	if err != nil {
		return ManualReviewRequestStatus{}, false, err
	}
	if version < 0 || readEvidence == nil || !canonicalManualJSON(source) || !canonicalManualJSON(feed) {
		return ManualReviewRequestStatus{}, false, ErrManualReviewIntegrity
	}
	var status ManualReviewRequestStatus
	var acquired bool
	err = s.Write(ctx, func(tx *sql.Tx) error {
		if admission != nil {
			if err := admission(ctx); err != nil {
				return err
			}
		}
		record, found, err := readManualReviewRequest(ctx, tx, request, owner)
		if err != nil {
			return err
		}
		if err := s.verifyManualReviewRequestAudit(ctx, tx); err != nil {
			return err
		}
		if found {
			record, err = s.pendingManualReviewState(ctx, tx, record)
			status = record.ManualReviewRequestStatus
			return err
		}
		if err := manualRuleStillCurrent(ctx, tx, version, feed); err != nil {
			return err
		}
		actual, err := readEvidence(ctx, tx)
		if err != nil {
			return err
		}
		if !bytes.Equal(source, actual) {
			return ErrManualReviewIntegrity
		}
		now := time.Now().UTC().UnixMilli()
		status = ManualReviewRequestStatus{ID: request.ID, Session: request.Session, State: "pending", RuleVersion: version,
			MaterialSHA256: reviewRunDigest(source), AdvisoriesSHA256: reviewRunDigest(feed), StartedMS: now, ExpiresMS: now + manualReviewLifetime(request.ModelTimeout).Milliseconds()}
		if err := s.Audit(ctx, tx, "manual_review_started", map[string]any{"request_id": request.ID, "request_version": 1, "session_id": request.Session,
			"owner_ref": owner, "state": status.State, "rule": version, "source_material_sha256": status.MaterialSHA256,
			"advisories_sha256": status.AdvisoriesSHA256, "started_ms": status.StartedMS, "expires_ms": status.ExpiresMS}); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT id,hash FROM audit ORDER BY id DESC LIMIT 1`).Scan(&status.AuditID, &status.AuditHash); err != nil {
			return err
		}
		acquired = true
		return nil
	})
	return status, acquired && err == nil, err
}

// EndManualReviewRequest is a terminal cancellation or failed-request receipt.
// Once recorded, neither a late result nor a repeat request can reopen it.
func (s *Store) EndManualReviewRequest(ctx context.Context, request ManualReviewRequest, state string, admission func(context.Context) error) (ManualReviewRequestStatus, bool, error) {
	owner, err := s.manualReviewRequestOwner(ctx, request)
	if err != nil {
		return ManualReviewRequestStatus{}, false, err
	}
	if state != "cancelled" && state != "failed" {
		return ManualReviewRequestStatus{}, false, ErrManualReviewRequestConflict
	}
	var status ManualReviewRequestStatus
	var found bool
	err = s.Write(ctx, func(tx *sql.Tx) error {
		if admission != nil {
			if err := admission(ctx); err != nil {
				return err
			}
		}
		record, ok, err := readManualReviewRequest(ctx, tx, request, owner)
		if err != nil || !ok {
			return err
		}
		if err := s.verifyManualReviewRequestAudit(ctx, tx); err != nil {
			return err
		}
		record, err = s.pendingManualReviewState(ctx, tx, record)
		if err != nil {
			return err
		}
		record, err = s.endManualReviewRequestTx(ctx, tx, record, state)
		if err != nil {
			return err
		}
		status, found = record.ManualReviewRequestStatus, true
		return nil
	})
	return status, found && err == nil, err
}

func (s *Store) checkManualReviewRequestTx(ctx context.Context, tx *sql.Tx, request ManualReviewRequest, receipt ManualReviewReceipt) (string, error) {
	owner, err := s.manualReviewRequestOwner(ctx, request)
	if err != nil {
		return "", err
	}
	record, found, err := readManualReviewRequest(ctx, tx, request, owner)
	if err != nil {
		return "", err
	}
	if !found || record.State != "pending" || time.Now().UTC().UnixMilli() >= record.ExpiresMS || record.RuleVersion != receipt.RuleVersion ||
		record.Session != receipt.Session || record.MaterialSHA256 != receipt.MaterialSHA256 || record.AdvisoriesSHA256 != receipt.AdvisoriesSHA256 {
		return "", ErrManualReviewRequestConflict
	}
	var reservations, matching int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(SUM(json_extract(detail,'$.call_id')=?),0) FROM audit WHERE action='model_call_reserved' AND CASE WHEN json_valid(detail) THEN json_extract(detail,'$.manual_review_request_id') END=?`, receipt.ModelCallID, request.ID).Scan(&reservations, &matching); err != nil {
		return "", err
	}
	if reservations > 1 || (reservations == 1) != receipt.ModelReserved || reservations != matching {
		return "", ErrManualReviewIntegrity
	}
	return record.StartHash, nil
}

func (s *Store) manualReviewReservationTx(ctx context.Context, tx *sql.Tx, slot int, reservation *reviewModelReservation) (string, error) {
	execution, ok := ctx.Value(manualReviewExecutionKey{}).(manualReviewExecution)
	if !ok {
		return "", nil
	}
	if slot != 0 || reservation.Function != "review_rank" {
		return "", ErrManualReviewRequestConflict
	}
	if execution.Admission != nil {
		if err := execution.Admission(ctx); err != nil {
			return "", err
		}
	}
	owner, err := s.manualReviewRequestOwner(ctx, execution.Request)
	if err != nil {
		return "", err
	}
	record, found, err := readManualReviewRequest(ctx, tx, execution.Request, owner)
	if err != nil {
		return "", err
	}
	if !found {
		return "", ErrManualReviewRequestConflict
	}
	if err := s.verifyManualReviewRequestAudit(ctx, tx); err != nil {
		return "", err
	}
	record, err = s.pendingManualReviewState(ctx, tx, record)
	if err != nil {
		return "", err
	}
	if record.State != "pending" {
		return "", ErrManualReviewRequestConflict
	}
	var charged bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM audit WHERE action='model_call_reserved' AND CASE WHEN json_valid(detail) THEN json_extract(detail,'$.manual_review_request_id') END=?)`, execution.Request.ID).Scan(&charged); err != nil {
		return "", err
	}
	if charged {
		return "", ErrManualReviewRequestConflict
	}
	return execution.Request.ID, nil
}
