package store

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/Coff0xc/sahara/internal/canonical"
)

// ErrWorkflowInvestigationAuthority means that the retained materialized
// investigation cannot be reconciled with its signed history. It must not
// be served as an authoritative prior decision.
var ErrWorkflowInvestigationAuthority = errors.New("workflow investigation history does not match its signed receipts")

const investigationScopeExpression = `CASE WHEN json_valid(detail) THEN json_extract(detail,'$.origin_commitment') END`

// Only investigation receipts participate in this lookup. Ordinary event
// and administrative audit writes do not enter the partial index.
const investigationScopeIndexSQL = `CREATE INDEX IF NOT EXISTS audit_investigation_origin_commitment
 ON audit((` + investigationScopeExpression + `), id)
 WHERE action IN ('workflow_investigation_recorded','workflow_investigation_retired');`

// The audit can prove that a particular origin previously had a history
// without retaining its raw event ID after lawful evidence cleanup.
func (s *Store) investigationOriginCommitment(origin string) string {
	mac := hmac.New(sha256.New, s.AuditKey)
	mac.Write([]byte("sahara/workflow-investigation-origin/v1\x00"))
	mac.Write([]byte(origin))
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *Store) verifyInvestigationAudit(ctx context.Context, tx *sql.Tx) error {
	valid, err := s.VerifyAuditTransaction(ctx, tx)
	if err != nil {
		return err
	}
	if !valid {
		return ErrWorkflowInvestigationAuthority
	}
	return nil
}

type investigationAuditReceipt struct {
	Digest            string `json:"revision_sha256"`
	Generation        int    `json:"generation"`
	Revision          int    `json:"revision"`
	Reason            string `json:"reason"`
	Status            string `json:"status"`
	PreviousWatermark *int64 `json:"previous_watermark"`
	OriginCommitment  string `json:"origin_commitment"`
}

type investigationAuditRow struct {
	created                             float64
	action, detail, previous, signature string
}

// The original writer hashes the revision with its predecessor's watermark
// before assigning the new audit sequence. Keep that historical contract.
func (s *Store) verifyInvestigationReceipt(ctx context.Context, tx *sql.Tx, revision WorkflowInvestigationRevision) (int64, error) {
	var audit investigationAuditRow
	err := tx.QueryRowContext(ctx, `SELECT created,action,detail,previous,hash FROM audit WHERE id=?`, revision.Watermark).
		Scan(&audit.created, &audit.action, &audit.detail, &audit.previous, &audit.signature)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrWorkflowInvestigationAuthority
	}
	if err != nil {
		return 0, err
	}
	return s.verifyInvestigationAuditRow(revision, audit)
}

func (s *Store) verifyInvestigationAuditRow(revision WorkflowInvestigationRevision, audit investigationAuditRow) (int64, error) {
	if err := s.verifyInvestigationAuditSignature(revision.Watermark, audit); err != nil {
		return 0, err
	}
	var receipt investigationAuditReceipt
	if audit.action != "workflow_investigation_recorded" ||
		json.Unmarshal([]byte(audit.detail), &receipt) != nil || receipt.PreviousWatermark == nil ||
		*receipt.PreviousWatermark < 0 || *receipt.PreviousWatermark >= revision.Watermark || receipt.Generation != revision.Generation ||
		receipt.Revision != revision.Revision || receipt.Reason != revision.Reason || receipt.Status != revision.Status ||
		receipt.OriginCommitment != "" && receipt.OriginCommitment != s.investigationOriginCommitment(revision.OriginEvent) {
		return 0, ErrWorkflowInvestigationAuthority
	}
	// The audit sequence was still the predecessor's sequence when hashed.
	revision.Watermark = *receipt.PreviousWatermark
	record, err := json.Marshal(revision)
	if err != nil {
		return 0, err
	}
	digest := sha256.Sum256(record)
	if receipt.Digest != hex.EncodeToString(digest[:]) {
		return 0, ErrWorkflowInvestigationAuthority
	}
	return *receipt.PreviousWatermark, nil
}

func (s *Store) verifyInvestigationAuditSignature(watermark int64, audit investigationAuditRow) error {
	message, err := canonical.Marshal([]any{watermark, audit.created, audit.action, audit.detail, audit.previous})
	if err != nil {
		return err
	}
	mac := hmac.New(sha256.New, s.AuditKey)
	mac.Write(message)
	if !hmac.Equal([]byte(audit.signature), []byte(hex.EncodeToString(mac.Sum(nil)))) {
		return ErrWorkflowInvestigationAuthority
	}
	return nil
}

type investigationRetirementReceipt struct {
	OriginCommitment string `json:"origin_commitment"`
	Generation       int    `json:"generation"`
	HeadWatermark    int64  `json:"head_watermark"`
	Revisions        int    `json:"revisions"`
}

const (
	investigationHistoryUnknown     = "unknown"
	investigationHistoryUnavailable = "history_unavailable"
	investigationHistoryRetired     = "history_retired"
)

// A wholly missing materialization cannot provide a historical decision.
// New scoped receipts distinguish a legitimately retired chain from a
// missing chain, without reversing the pseudonym or resurrecting its facts.
func (s *Store) missingInvestigationStatus(ctx context.Context, tx *sql.Tx, origin string, generation int, knowledge int64) (string, error) {
	commitment := s.investigationOriginCommitment(origin)
	rows, err := tx.QueryContext(ctx, `SELECT id,created,action,detail,previous,hash FROM audit
 WHERE action IN ('workflow_investigation_recorded','workflow_investigation_retired') AND (`+investigationScopeExpression+`)=? ORDER BY id`, commitment)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var last int64
	var revision int
	var known, retired bool
	var retirement investigationRetirementReceipt
	for rows.Next() {
		var watermark int64
		var audit investigationAuditRow
		if err := rows.Scan(&watermark, &audit.created, &audit.action, &audit.detail, &audit.previous, &audit.signature); err != nil {
			return "", err
		}
		if err := s.verifyInvestigationAuditSignature(watermark, audit); err != nil {
			return "", err
		}
		switch audit.action {
		case "workflow_investigation_recorded":
			var r investigationAuditReceipt
			if json.Unmarshal([]byte(audit.detail), &r) != nil || r.OriginCommitment != commitment || r.PreviousWatermark == nil || r.Revision < 1 ||
				*r.PreviousWatermark < 0 || *r.PreviousWatermark >= watermark || (r.Revision == 1) != (*r.PreviousWatermark == 0) {
				return "", ErrWorkflowInvestigationAuthority
			}
			if r.Generation != generation {
				continue
			}
			if retired || last != 0 && (*r.PreviousWatermark != last || r.Revision != revision+1) {
				return "", ErrWorkflowInvestigationAuthority
			}
			last, revision = watermark, r.Revision
			known = known || knowledge == 0 || watermark <= knowledge
		case "workflow_investigation_retired":
			var r investigationRetirementReceipt
			if json.Unmarshal([]byte(audit.detail), &r) != nil || r.OriginCommitment != commitment || r.HeadWatermark <= 0 || r.HeadWatermark >= watermark || r.Revisions < 1 {
				return "", ErrWorkflowInvestigationAuthority
			}
			if r.Generation != generation {
				continue
			}
			if retired || last != 0 && (r.HeadWatermark != last || r.Revisions != revision) {
				return "", ErrWorkflowInvestigationAuthority
			}
			retired = true
			retirement = r
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return "", err
	}
	if retired {
		// A history predating scoped receipts may contain only the new signed
		// retirement declaration. Verify its exact older signed head as well.
		if last == 0 {
			var audit investigationAuditRow
			err := tx.QueryRowContext(ctx, `SELECT created,action,detail,previous,hash FROM audit WHERE id=?`, retirement.HeadWatermark).
				Scan(&audit.created, &audit.action, &audit.detail, &audit.previous, &audit.signature)
			if errors.Is(err, sql.ErrNoRows) {
				return "", ErrWorkflowInvestigationAuthority
			}
			if err != nil {
				return "", err
			}
			if err := s.verifyInvestigationAuditSignature(retirement.HeadWatermark, audit); err != nil {
				return "", err
			}
			var old investigationAuditReceipt
			if audit.action != "workflow_investigation_recorded" || json.Unmarshal([]byte(audit.detail), &old) != nil ||
				old.Generation != generation || old.Revision != retirement.Revisions || old.Status != "review" {
				return "", ErrWorkflowInvestigationAuthority
			}
		}
		return investigationHistoryRetired, nil
	}
	if known {
		return investigationHistoryUnavailable, nil
	}
	return investigationHistoryUnknown, nil
}

// Retention removes complete closed histories only. A retained group must
// therefore start at revision one, contain every signed predecessor, and
// include the last signed successor. Check the complete group even when a
// caller requests an older watermark or only one row of a page.
func (s *Store) verifiedInvestigationHead(ctx context.Context, tx *sql.Tx, origin string, generation int) (WorkflowInvestigationRevision, error) {
	var head WorkflowInvestigationRevision
	rows, err := tx.QueryContext(ctx, `SELECT `+investigationColumns+`,
 COALESCE(a.created,0),COALESCE(a.action,''),COALESCE(a.detail,''),COALESCE(a.previous,''),COALESCE(a.hash,'')
 FROM workflow_investigation_revisions i LEFT JOIN audit a ON a.id=i.watermark
 WHERE origin_event=? AND generation=? ORDER BY revision`, origin, generation)
	if err != nil {
		return head, err
	}
	defer rows.Close()
	for rows.Next() {
		var r WorkflowInvestigationRevision
		var audit investigationAuditRow
		if err := rows.Scan(&r.Watermark, &r.OriginEvent, &r.Generation, &r.Revision, &r.DestinationEvent, &r.NodeID, &r.Status, &r.Reason, &r.RecordedAt,
			&audit.created, &audit.action, &audit.detail, &audit.previous, &audit.signature); err != nil {
			return head, err
		}
		previous, err := s.verifyInvestigationAuditRow(r, audit)
		if err != nil {
			return head, err
		}
		if r.Revision != head.Revision+1 || previous != head.Watermark || r.Watermark <= head.Watermark {
			return head, ErrWorkflowInvestigationAuthority
		}
		head = r
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return head, err
	}
	if head.Watermark == 0 {
		return head, sql.ErrNoRows
	}
	var successor bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM audit WHERE id>? AND action='workflow_investigation_recorded'
 AND json_extract(detail,'$.previous_watermark')=?)`, head.Watermark, head.Watermark).Scan(&successor); err != nil {
		return head, err
	}
	if successor {
		return head, ErrWorkflowInvestigationAuthority
	}
	// Previously retired facts cannot become authoritative again by
	// reintroducing a valid old materialization from a backup.
	var retired bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM audit
 WHERE action IN ('workflow_investigation_recorded','workflow_investigation_retired')
 AND (`+investigationScopeExpression+`)=? AND action='workflow_investigation_retired' AND
 CASE WHEN json_valid(detail) THEN json_extract(detail,'$.generation') END=?)`,
		s.investigationOriginCommitment(origin), generation).Scan(&retired); err != nil {
		return head, err
	}
	if retired {
		return head, ErrWorkflowInvestigationAuthority
	}
	return head, nil
}

type handoffInvestigationCandidate struct {
	origin, destination, node string
}

type investigationReader interface {
	auditSource
	retentionReader
}

// Fetch all relevant retained histories together in the same read snapshot.
// Legacy references without a recorded investigation keep their existing
// evidence semantics; a retained but unconfirmed or unverifiable history
// can only suppress a relationship. A second bounded-query pass detects
// signed successors missing from the materialized histories. No SQL round
// trip is performed per edge, including in a complete graph reconstruction.
func (s *Store) currentHandoffSupport(ctx context.Context, reader investigationReader, candidates []handoffInvestigationCandidate) (map[string]bool, error) {
	supported := make(map[string]bool, len(candidates))
	byOrigin := make(map[string]handoffInvestigationCandidate, len(candidates))
	bad := make(map[string]bool)
	var origins []string
	for _, c := range candidates {
		if saved, found := byOrigin[c.origin]; found {
			if saved != c {
				bad[c.origin] = true
				supported[c.origin] = false
			}
			continue
		}
		origins = append(origins, c.origin)
		byOrigin[c.origin], supported[c.origin] = c, true
	}
	if len(origins) == 0 {
		return supported, nil
	}
	present, err := hasInvestigations(ctx, reader)
	if err != nil {
		return nil, err
	}
	if !present {
		return supported, nil
	}
	input, err := json.Marshal(origins)
	if err != nil {
		return nil, err
	}
	rows, err := reader.QueryContext(ctx, `SELECT `+investigationColumns+`,
 COALESCE(a.created,0),COALESCE(a.action,''),COALESCE(a.detail,''),COALESCE(a.previous,''),COALESCE(a.hash,'')
 FROM json_each(?) j CROSS JOIN workflow_investigation_revisions i ON i.origin_event=j.value
 LEFT JOIN audit a ON a.id=i.watermark ORDER BY i.origin_event,i.generation,i.revision`, string(input))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	heads := make(map[string]WorkflowInvestigationRevision)
	for rows.Next() {
		var r WorkflowInvestigationRevision
		var audit investigationAuditRow
		if err := rows.Scan(&r.Watermark, &r.OriginEvent, &r.Generation, &r.Revision, &r.DestinationEvent, &r.NodeID, &r.Status, &r.Reason, &r.RecordedAt,
			&audit.created, &audit.action, &audit.detail, &audit.previous, &audit.signature); err != nil {
			return nil, err
		}
		supported[r.OriginEvent] = false
		if bad[r.OriginEvent] {
			continue
		}
		head := heads[r.OriginEvent]
		previous, err := s.verifyInvestigationAuditRow(r, audit)
		if err != nil && !errors.Is(err, ErrWorkflowInvestigationAuthority) {
			return nil, err
		}
		if err != nil || (head.Watermark != 0 && head.Generation != r.Generation) || r.Revision != head.Revision+1 || previous != head.Watermark || r.Watermark <= head.Watermark {
			bad[r.OriginEvent] = true
			continue
		}
		heads[r.OriginEvent] = r
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	if err := s.checkHandoffInvestigationScopes(ctx, reader, origins, heads, supported, bad); err != nil {
		return nil, err
	}
	var watermarks []int64
	byWatermark := make(map[int64]string)
	var earliest int64
	for origin, head := range heads {
		c := byOrigin[origin]
		if bad[origin] || head.Status != "confirmed" || head.DestinationEvent != c.destination || head.NodeID != c.node {
			continue
		}
		supported[origin] = true
		watermarks = append(watermarks, head.Watermark)
		byWatermark[head.Watermark] = origin
		if earliest == 0 || head.Watermark < earliest {
			earliest = head.Watermark
		}
	}
	if len(watermarks) == 0 {
		return supported, nil
	}
	input, err = json.Marshal(watermarks)
	if err != nil {
		return nil, err
	}
	// IN materializes the set of candidate watermarks; SQLite scans the
	// audit suffix once, rather than running a successor lookup for each.
	rows, err = reader.QueryContext(ctx, `SELECT json_extract(detail,'$.previous_watermark') FROM audit
 WHERE id>? AND action='workflow_investigation_recorded'
 AND CASE WHEN json_valid(detail) THEN json_extract(detail,'$.previous_watermark') END
 IN (SELECT value FROM json_each(?))`, earliest, string(input))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var prior int64
		if err := rows.Scan(&prior); err != nil {
			return nil, err
		}
		supported[byWatermark[prior]] = false
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return supported, nil
}

// A recorded or retired generation must never fall back to an unreviewed
// reference when its materialization disappears. Check all candidate tags
// at once, including ones with a retained head in another generation.
func (s *Store) checkHandoffInvestigationScopes(ctx context.Context, reader investigationReader, origins []string, heads map[string]WorkflowInvestigationRevision, supported, bad map[string]bool) error {
	commitments := make([]string, 0, len(origins))
	byCommitment := make(map[string]string, len(origins))
	for _, origin := range origins {
		if bad[origin] {
			continue
		}
		tag := s.investigationOriginCommitment(origin)
		commitments = append(commitments, tag)
		byCommitment[tag] = origin
	}
	if len(commitments) == 0 {
		return nil
	}
	input, err := json.Marshal(commitments)
	if err != nil {
		return err
	}
	rows, err := reader.QueryContext(ctx, `SELECT DISTINCT (`+investigationScopeExpression+`),
 CASE WHEN json_valid(detail) THEN json_extract(detail,'$.generation') END, action FROM audit
 WHERE action IN ('workflow_investigation_recorded','workflow_investigation_retired')
 AND (`+investigationScopeExpression+`) IN (SELECT value FROM json_each(?))`, string(input))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var tag, action string
		var generation sql.NullInt64
		if err := rows.Scan(&tag, &generation, &action); err != nil {
			return err
		}
		origin := byCommitment[tag]
		head := heads[origin]
		if head.Watermark == 0 || !generation.Valid || generation.Int64 != int64(head.Generation) || action == "workflow_investigation_retired" {
			supported[origin] = false
			bad[origin] = true
		}
	}
	return rows.Err()
}
