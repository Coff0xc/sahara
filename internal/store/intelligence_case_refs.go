package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"

	"github.com/Coff0xc/sahara/internal/casework"
)

type IntelligenceCaseReference struct {
	Source string `json:"source_id"`
	Record string `json:"record_id"`
	Digest string `json:"sha256"`
}

type IntelligenceCaseReferences struct {
	Cases              []string `json:"related_cases"`
	Status             string   `json:"related_cases_status"`
	UnavailableSources int      `json:"related_cases_unavailable_references"`
	UnverifiedCases    int      `json:"related_cases_unverified_count"`
	Truncated          bool     `json:"related_cases_truncated"`
}

// CurrentIntelligenceCaseReferences checks the precise explicit packet revision before
// resolving its existing approved sources. Center case facts and signed source
// decisions share a read snapshot; independent source availability is checked
// at lookup time. No source or case is added to the packet.
func (s *Store) CurrentIntelligenceCaseReferences(ctx context.Context, id string, version int, digest string,
	resolve func(context.Context) ([]IntelligenceCaseReference, int, string),
) (IntelligenceCaseReferences, error) {
	result := IntelligenceCaseReferences{Cases: []string{}, Status: "packet_unbound"}
	err := s.Read(ctx, func(tx *sql.Tx) error {
		if valid, err := s.verifyAudit(ctx, tx); err != nil {
			return err
		} else if !valid {
			return ErrCaseSourceIntegrity
		}
		var latest int
		var raw []byte
		if err := tx.QueryRowContext(ctx, `SELECT version,record FROM intelligence_versions WHERE id=? ORDER BY version DESC LIMIT 1`, id).Scan(&latest, &raw); err != nil {
			return err
		}
		checksum := sha256.Sum256(raw)
		if latest != version || hex.EncodeToString(checksum[:]) != digest {
			return ErrStateConflict
		}
		var count int
		var signedDigest sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT count(*),max(json_extract(detail,'$.record_sha256')) FROM audit
			WHERE action='intelligence_revision' AND json_extract(detail,'$.id')=? AND json_extract(detail,'$.version')=?`, id, version).Scan(&count, &signedDigest); err != nil {
			return err
		}
		if count > 1 || signedDigest.Valid && signedDigest.String != digest {
			return ErrCaseSourceIntegrity
		}
		if count != 1 || !signedDigest.Valid {
			return nil // Legacy history is readable, with no verified current reference claim.
		}
		refs, unavailable, status := resolve(ctx)
		result.Status, result.UnavailableSources = status, unavailable
		if status != "verified_current" && status != "partial" || len(refs) == 0 {
			return nil
		}
		body, err := json.Marshal(refs)
		if err != nil {
			return err
		}
		// The existing display cap applies to original signed candidates. One
		// extra candidate allows the caller to disclose truncated verification.
		rows, err := tx.QueryContext(ctx, `WITH decisions AS (
			SELECT json_extract(detail,'$.case_id') cid,json_extract(detail,'$.decision') d FROM audit WHERE action='case_source_decision'
		), matched AS (
			SELECT a.cid,a.d,json_extract(ref.value,'$.sha256') digest
			FROM decisions a JOIN json_each(?) ref ON json_extract(a.d,'$.source_id')=json_extract(ref.value,'$.source_id')
			AND json_extract(a.d,'$.record_id')=json_extract(ref.value,'$.record_id')
			WHERE json_extract(a.d,'$.action')='associate' AND json_extract(a.d,'$.kind')='external_observation' AND NOT EXISTS (
				SELECT 1 FROM decisions w WHERE w.cid=a.cid AND json_extract(w.d,'$.withdraws')=json_extract(a.d,'$.operation_id'))
		), candidates AS (SELECT DISTINCT cid FROM matched ORDER BY cid LIMIT 51)
		SELECT m.cid,m.d,m.digest FROM matched m JOIN candidates c ON c.cid=m.cid ORDER BY m.cid`, string(body))
		if err != nil {
			return err
		}
		defer rows.Close()
		var order []string
		matched := make(map[string][]SourceDecision)
		for rows.Next() {
			var cid, rawDecision, sourceDigest string
			var decision SourceDecision
			if err := rows.Scan(&cid, &rawDecision, &sourceDigest); err != nil {
				return err
			}
			if !casework.ValidID(cid) || json.Unmarshal([]byte(rawDecision), &decision) != nil || len(matched[cid]) >= casework.MaxSources {
				return ErrCaseSourceIntegrity
			}
			if _, ok := matched[cid]; !ok {
				order = append(order, cid)
				matched[cid] = nil
			}
			if decision.Digest == sourceDigest {
				matched[cid] = append(matched[cid], decision)
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if len(order) > 50 {
			order = order[:50]
			result.Truncated = true
		}
		for _, cid := range order {
			if len(matched[cid]) == 0 {
				result.UnverifiedCases++
				continue
			}
			snapshot, err := caseSnapshot(ctx, tx, cid)
			if errors.Is(err, ErrOperationMissing) {
				result.UnverifiedCases++
				continue
			}
			if err != nil {
				return err
			}
			verified, err := signedIntelligenceCaseHistory(ctx, tx, snapshot)
			if err != nil {
				return err
			}
			if !verified {
				result.UnverifiedCases++
				continue
			}
			retained := make(map[string]bool)
			for _, fact := range slices.Concat(snapshot.Facts, snapshot.Related) {
				retained[fact.ID] = true
			}
			if slices.ContainsFunc(matched[cid], func(d SourceDecision) bool {
				return d.Revision == snapshot.Case.Revision && retained[d.Event]
			}) {
				result.Cases = append(result.Cases, cid)
			} else {
				result.UnverifiedCases++
			}
		}
		if result.UnverifiedCases > 0 || result.Truncated {
			result.Status = "partial"
		}
		return nil
	})
	if err != nil {
		return IntelligenceCaseReferences{}, err
	}
	return result, nil
}

// The chain was verified in the caller's transaction. Compare its existing
// case-specific decisions with the locally retained revision before relying on
// membership found in the case snapshot.
func signedIntelligenceCaseHistory(ctx context.Context, tx *sql.Tx, snapshot casework.Snapshot) (bool, error) {
	if snapshot.Case.Revision != len(snapshot.Reviews)+1 {
		return false, nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT action,detail FROM audit WHERE json_extract(detail,'$.case_id')=?
		AND action IN ('case_opened','case_associate','case_withdraw','case_revoke_decoy') ORDER BY id`, snapshot.Case.ID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	position := 0
	for rows.Next() {
		var action, raw string
		var detail struct {
			Event    string          `json:"event_id"`
			Review   casework.Review `json:"receipt"`
			Revision int             `json:"revision"`
		}
		if err := rows.Scan(&action, &raw); err != nil {
			return false, err
		}
		if json.Unmarshal([]byte(raw), &detail) != nil {
			return false, nil
		}
		if position == 0 {
			if action != "case_opened" || detail.Event != snapshot.Case.Anchor {
				return false, nil
			}
		} else if position > len(snapshot.Reviews) || action != "case_"+detail.Review.Action || detail.Revision != position+1 || detail.Review != snapshot.Reviews[position-1] {
			return false, nil
		}
		position++
	}
	return position == snapshot.Case.Revision, rows.Err()
}
