package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/Coff0xc/sahara/internal/canonical"
)

var ErrManualReviewIntegrity = errors.New("manual review material or provider outcome cannot be verified")

type ManualReviewReceipt struct {
	Version                int    `json:"receipt_version"`
	RequestID              string `json:"request_id,omitempty"`
	AuditID                int64  `json:"audit_id"`
	AuditHash              string `json:"audit_hash"`
	Session                string `json:"session_id"`
	RuleVersion            int    `json:"rule_version"`
	Source                 string `json:"source"`
	ResultSHA256           string `json:"result_sha256"`
	MaterialSHA256         string `json:"source_material_sha256"`
	AdvisoriesSHA256       string `json:"advisories_sha256"`
	ModelCallID            string `json:"model_call_id,omitempty"`
	ModelReserved          bool   `json:"model_reserved"`
	ModelOutcome           string `json:"model_outcome_status"`
	ReservationAuditSHA256 string `json:"reservation_audit_sha256,omitempty"`
	OutcomeAuditSHA256     string `json:"outcome_audit_sha256,omitempty"`
	ProviderInputSHA256    string `json:"provider_input_sha256,omitempty"`
	ProviderOutputSHA256   string `json:"provider_output_sha256,omitempty"`
	ProviderPrice          string `json:"provider_price,omitempty"`
}

type manualReviewResult struct {
	Session  string `json:"session"`
	Protocol string `json:"protocol"`
	Source   string `json:"source"`
	Reason   string `json:"reason"`
	Reserved bool   `json:"reserved"`
	CallID   string `json:"model_call_id"`
	Steps    int    `json:"steps"`
	Sample   int    `json:"sample"`
	Retained int    `json:"retained"`
	Related  int    `json:"related"`
}

type manualReviewSourceEvent struct {
	ID      string   `json:"id"`
	Created float64  `json:"created"`
	Signals []string `json:"signals"`
}

type manualReviewSource struct {
	Session  string                     `json:"session"`
	Protocol string                     `json:"protocol"`
	Steps    int                        `json:"steps"`
	Sample   int                        `json:"sample"`
	Retained int                        `json:"retained"`
	Related  int                        `json:"related"`
	Evidence map[string]json.RawMessage `json:"evidence"`
	Events   []manualReviewSourceEvent  `json:"events"`
}

func canonicalManualJSON(raw []byte) bool {
	if !json.Valid(raw) || canonical.ValidateUniqueJSONKeys(raw) != nil {
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var data any
	if decoder.Decode(&data) != nil {
		return false
	}
	encoded, err := canonical.Marshal(data)
	return err == nil && bytes.Equal(raw, encoded)
}

func manualRuleStillCurrent(ctx context.Context, tx *sql.Tx, version int, feed []byte) error {
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='review_rules' AND type='table')`).Scan(&exists); err != nil {
		return err
	}
	current, stored := 0, []byte("[]")
	if exists {
		err := tx.QueryRowContext(ctx, `SELECT version,advisories FROM review_rules WHERE id=1`).Scan(&current, &stored)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	var data any
	decoder := json.NewDecoder(bytes.NewReader(stored))
	decoder.UseNumber()
	if current != version || canonical.ValidateUniqueJSONKeys(stored) != nil || decoder.Decode(&data) != nil {
		return ErrReviewVersion
	}
	if data == nil {
		data = []any{}
	}
	actual, err := canonical.Marshal(data)
	if err != nil || !bytes.Equal(feed, actual) {
		return ErrReviewVersion
	}
	return nil
}

// Check that the original retained event sample and its observation cutoff
// remain available when this manual material is signed. Later observations
// may extend the session, but earlier evidence must not silently disappear.
func manualSourceStillRetained(ctx context.Context, tx *sql.Tx, material manualReviewSource) error {
	var steps, retained int
	var protocol string
	if err := tx.QueryRowContext(ctx, `SELECT steps,transport FROM sessions WHERE id=?`, material.Session).Scan(&steps, &protocol); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrManualReviewIntegrity
		}
		return err
	}
	if steps < material.Steps || protocol != material.Protocol {
		return ErrManualReviewIntegrity
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM events WHERE session_id=? AND seq<=?`, material.Session, material.Steps).Scan(&retained); err != nil {
		return err
	}
	if retained != material.Retained {
		return ErrManualReviewIntegrity
	}
	known := map[string]manualReviewSourceEvent{}
	ids := []string{}
	for index, event := range material.Events {
		if event.ID == "" {
			if material.Retained >= material.Steps || index != len(material.Events)-1 || event.Created != 0 || len(event.Signals) != 0 {
				return ErrManualReviewIntegrity
			}
			continue
		}
		if _, exists := known[event.ID]; exists || !validModelCallID(event.ID) {
			return ErrManualReviewIntegrity
		}
		known[event.ID] = event
		ids = append(ids, event.ID)
	}
	if len(ids) != material.Sample || len(ids) == 0 {
		return ErrManualReviewIntegrity
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,created,signals FROM events WHERE session_id=? AND seq<=? AND id IN (SELECT value FROM json_each(?)) ORDER BY seq`, material.Session, material.Steps, string(encoded))
	if err != nil {
		return err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var event manualReviewSourceEvent
		var signals string
		if err := rows.Scan(&event.ID, &event.Created, &signals); err != nil {
			return err
		}
		original, exists := known[event.ID]
		if !exists || count >= len(ids) || event.ID != ids[count] || json.Unmarshal([]byte(signals), &event.Signals) != nil || original.Created != event.Created || !slices.Equal(original.Signals, event.Signals) {
			return ErrManualReviewIntegrity
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if count != len(ids) {
		return ErrManualReviewIntegrity
	}
	return nil
}

type manualProviderRecord struct {
	CallID    string `json:"call_id"`
	RequestID string `json:"manual_review_request_id"`
	Function  string `json:"function"`
	Model     string `json:"model"`
	Version   int    `json:"version"`
	Slot      *int   `json:"review_slot"`
	RuleCap   *int   `json:"rule_call_budget"`
	DailyCap  *int   `json:"daily_call_budget"`
	Reserved  *bool  `json:"budget_reserved"`
	Result    string `json:"result"`
	Reason    string `json:"reason"`
	Hash      string `json:"-"`
	Raw       string `json:"-"`
}

// Link only existing signed outcomes. An unclosed or absent attempt remains
// explicitly unverified on a deterministic fallback; it cannot substantiate
// a successful model contribution or known provider price.
func (s *Store) linkManualProvider(ctx context.Context, tx *sql.Tx, result manualReviewResult, receipt *ManualReviewReceipt) error {
	if result.CallID == "" {
		if result.Source == "model" || result.Reserved {
			return ErrManualReviewIntegrity
		}
		receipt.ModelOutcome = "not_requested"
		return nil
	}
	if !validModelCallID(result.CallID) {
		return ErrManualReviewIntegrity
	}
	var linked bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM audit WHERE (action IN ('session_reviewed','review_local_run_committed') AND json_extract(detail,'$.model_call_id')=?) OR (action='review_run_committed' AND json_extract(detail,'$.call_id')=?))`, result.CallID, result.CallID).Scan(&linked); err != nil {
		return err
	}
	if linked {
		return ErrManualReviewIntegrity
	}
	rows, err := tx.QueryContext(ctx, `SELECT action,detail,hash FROM audit WHERE action IN ('model_call_reserved','model_call') AND json_extract(detail,'$.call_id')=? ORDER BY id`, result.CallID)
	if err != nil {
		return err
	}
	var reservation, outcome *manualProviderRecord
	valid := true
	for rows.Next() {
		var action string
		item := &manualProviderRecord{}
		if err := rows.Scan(&action, &item.Raw, &item.Hash); err != nil {
			rows.Close()
			return err
		}
		if json.Unmarshal([]byte(item.Raw), item) != nil || item.CallID != result.CallID || item.RequestID != receipt.RequestID || item.Function != "review_rank" || item.Version != 1 || !modelAlias.MatchString(item.Model) || item.Slot == nil || *item.Slot != 0 || item.RuleCap == nil || item.DailyCap == nil || !(reviewModelBudget{0, *item.RuleCap, *item.DailyCap}).valid() || !reviewExchangeDigest.MatchString(item.Hash) {
			valid = false
			break
		}
		switch action {
		case "model_call_reserved":
			if reservation != nil || outcome != nil {
				valid = false
			}
			reservation = item
		case "model_call":
			if outcome != nil || item.Reserved == nil {
				valid = false
			}
			outcome = item
		}
		if !valid {
			break
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if outcome != nil {
		if outcome.Reserved == nil || *outcome.Reserved != (reservation != nil) || *outcome.Reserved != result.Reserved {
			valid = false
		}
		if reservation != nil && (reservation.Model != outcome.Model || *reservation.DailyCap != *outcome.DailyCap || *reservation.RuleCap != *outcome.RuleCap) {
			valid = false
		}
	}
	if !valid && receipt.RequestID != "" {
		return ErrManualReviewIntegrity
	}
	if valid && reservation != nil && result.Reserved {
		receipt.ReservationAuditSHA256 = reservation.Hash
	}
	if valid && outcome != nil && outcome.Result == "success" {
		exchange, found, err := reviewRankCall(ctx, tx, result.CallID, 0)
		if err != nil {
			return err
		}
		if found && exchange.hash == outcome.Hash {
			provider, err := decodeReviewProviderEvidence([]byte(outcome.Raw))
			if err != nil {
				return err
			}
			receipt.OutcomeAuditSHA256 = outcome.Hash
			receipt.ProviderInputSHA256, receipt.ProviderOutputSHA256 = provider.InputSHA256, provider.OutputSHA256
			if result.Source == "model" && result.Reason == "ranked" {
				receipt.ModelOutcome, receipt.ProviderPrice = "success", exchange.price
				return nil
			}
			if result.Source == "deterministic" {
				receipt.ModelOutcome = "success_not_used"
				return nil
			}
		}
	}
	if result.Source == "model" {
		return ErrManualReviewIntegrity
	}
	if valid && outcome != nil && (outcome.Result == "failure" || outcome.Result == "skipped" && reservation == nil) && (outcome.Reason == result.Reason || result.Reason == "audit_failed") {
		receipt.OutcomeAuditSHA256, receipt.ModelOutcome = outcome.Hash, outcome.Result
		return nil
	}
	if valid && outcome == nil && reservation != nil && result.Reserved {
		receipt.ModelOutcome = "awaiting_outcome"
		return nil
	}
	receipt.ModelOutcome = "unverified"
	return nil
}

// ManualReviewEvidenceReader recomputes the original read-only material on the
// same writer transaction, after scope admission and before any signed result.
type ManualReviewEvidenceReader func(context.Context, *sql.Tx) ([]byte, error)

// CommitManualReview signs the exact returned report and the read-only
// material used to construct it. Material bytes are validated and discarded,
// and only their commitments and actual linked call evidence enter audit.
func (s *Store) CommitManualReview(ctx context.Context, id string, version int, raw, source, feed []byte, request *ManualReviewRequest, readEvidence ManualReviewEvidenceReader, admission func(context.Context) error) (ManualReviewReceipt, error) {
	var receipt ManualReviewReceipt
	var result manualReviewResult
	var material manualReviewSource
	var resultFields map[string]json.RawMessage
	var advisories []json.RawMessage
	if readEvidence == nil || !validModelCallID(id) || version < 0 || !canonicalManualJSON(raw) || !canonicalManualJSON(source) || !canonicalManualJSON(feed) ||
		json.Unmarshal(raw, &result) != nil || json.Unmarshal(raw, &resultFields) != nil || json.Unmarshal(source, &material) != nil || json.Unmarshal(feed, &advisories) != nil ||
		result.Session != id || material.Session != id || result.Protocol != material.Protocol || result.Steps != material.Steps || result.Sample != material.Sample || result.Retained != material.Retained || result.Related != material.Related ||
		result.Sample < 1 || result.Sample > 64 || result.Retained < result.Sample || result.Steps < result.Retained || result.Source != "model" && result.Source != "deterministic" || !modelAlias.MatchString(result.Reason) {
		return receipt, ErrManualReviewIntegrity
	}
	if len(material.Evidence) == 0 {
		return receipt, ErrManualReviewIntegrity
	}
	expectedEvents := result.Sample
	if result.Retained < result.Steps {
		expectedEvents++
	}
	if len(material.Events) != expectedEvents {
		return receipt, ErrManualReviewIntegrity
	}
	for key, expected := range material.Evidence {
		if !bytes.Equal(resultFields[key], expected) {
			return receipt, ErrManualReviewIntegrity
		}
	}
	receipt = ManualReviewReceipt{Version: 1, Session: id, RuleVersion: version, Source: result.Source, ResultSHA256: reviewRunDigest(raw), MaterialSHA256: reviewRunDigest(source), AdvisoriesSHA256: reviewRunDigest(feed), ModelCallID: result.CallID, ModelReserved: result.Reserved}
	err := s.Write(ctx, func(tx *sql.Tx) error {
		if admission != nil {
			if err := admission(ctx); err != nil {
				return err
			}
		}
		if err := manualRuleStillCurrent(ctx, tx, version, feed); err != nil {
			return err
		}
		if err := manualSourceStillRetained(ctx, tx, material); err != nil {
			return err
		}
		actual, err := readEvidence(ctx, tx)
		if err != nil {
			return err
		}
		if !bytes.Equal(actual, source) {
			return ErrManualReviewIntegrity
		}
		valid, err := s.VerifyAuditTransaction(ctx, tx)
		if err != nil {
			return err
		}
		if !valid {
			return ErrManualReviewIntegrity
		}
		var requestStartHash string
		if request != nil {
			requestStartHash, err = s.checkManualReviewRequestTx(ctx, tx, *request, receipt)
			if err != nil {
				return err
			}
			receipt.RequestID = request.ID
		}
		if err := s.linkManualProvider(ctx, tx, result, &receipt); err != nil {
			return err
		}
		detail := map[string]any{"session_id": id, "source": result.Source, "rule": version, "receipt_version": receipt.Version, "result_sha256": receipt.ResultSHA256,
			"source_material_sha256": receipt.MaterialSHA256, "advisories_sha256": receipt.AdvisoriesSHA256, "model_reserved": receipt.ModelReserved, "model_outcome_status": receipt.ModelOutcome}
		if request != nil {
			detail["request_id"], detail["request_version"], detail["request_started_audit_sha256"] = request.ID, 1, requestStartHash
		}
		for key, value := range map[string]string{"model_call_id": receipt.ModelCallID, "reservation_audit_sha256": receipt.ReservationAuditSHA256, "outcome_audit_sha256": receipt.OutcomeAuditSHA256, "provider_input_sha256": receipt.ProviderInputSHA256, "provider_output_sha256": receipt.ProviderOutputSHA256, "provider_price": receipt.ProviderPrice} {
			if value != "" {
				detail[key] = value
			}
		}
		if err := s.Audit(ctx, tx, "session_reviewed", detail); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT id,hash FROM audit ORDER BY id DESC LIMIT 1`).Scan(&receipt.AuditID, &receipt.AuditHash)
	})
	if err != nil {
		return ManualReviewReceipt{}, err
	}
	return receipt, nil
}
