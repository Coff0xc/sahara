package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"slices"

	"github.com/Coff0xc/sahara/internal/casework"
)

var ErrRegressionEvidenceUnavailable = errors.New("regression source evidence is unavailable")
var ErrRegressionEvidenceChanged = errors.New("regression source evidence has changed")

// VerifyRegressionEvidenceTx checks the retained source of an already
// authenticated, frozen case. Only the evidence referenced by the regression
// is required. The caller owns the transaction and independently verifies the
// frozen case and report signatures before using this method.
func (s *Store) VerifyRegressionEvidenceTx(ctx context.Context, tx *sql.Tx, frozen casework.Snapshot, required []string, edges []casework.Edge) error {
	record, root, err := caseRecord(ctx, tx, frozen.Case.ID)
	if errors.Is(err, ErrOperationMissing) {
		return ErrRegressionEvidenceUnavailable
	}
	if err != nil {
		return err
	}
	if record != frozen.Case {
		return ErrRegressionEvidenceChanged
	}
	reviews, err := caseReviews(ctx, tx, record.ID)
	if err != nil {
		return err
	}
	if !slices.Equal(reviews, frozen.Reviews) {
		return ErrRegressionEvidenceChanged
	}
	expected := make(map[string]casework.Fact, len(frozen.Facts))
	for _, fact := range frozen.Facts {
		expected[fact.ID] = fact
	}
	anchor, ok := expected[record.Anchor]
	if !ok {
		return ErrRegressionEvidenceUnavailable
	}
	if anchor.Session != root {
		return ErrRegressionEvidenceChanged
	}
	ids := map[string]bool{record.Anchor: true}
	for _, id := range required {
		ids[id] = true
	}
	for _, edge := range edges {
		if !slices.Contains(frozen.Edges, edge) {
			return ErrRegressionEvidenceChanged
		}
		ids[edge.Origin], ids[edge.Destination] = true, true
	}
	if len(ids) > casework.MaxEvents {
		return ErrRegressionEvidenceUnavailable
	}
	var input []string
	for id := range ids {
		if _, ok := expected[id]; !ok {
			return ErrRegressionEvidenceUnavailable
		}
		input = append(input, id)
	}
	slices.Sort(input)
	encoded, err := json.Marshal(input)
	if err != nil {
		return err
	}
	// The case format signs normalized facts, not ciphertext bytes. Require
	// a retained, nonempty node-owned evidence row and compare the actual
	// projected fact against the value in the signed bundle.
	rows, err := tx.QueryContext(ctx, caseFactQuery+` WHERE e.id IN (SELECT value FROM json_each(?))
 AND v.sealed<>'' AND s.sensor_id IN (v.node_id||'-http',v.node_id||'-ssh',v.node_id||'-agent')`, string(encoded))
	if err != nil {
		return err
	}
	defer rows.Close()
	current := make([]casework.Fact, 0, len(ids))
	for rows.Next() {
		fact, err := scanCaseFact(rows, func(casework.Gap) {})
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(fact, expected[fact.ID]) {
			return ErrRegressionEvidenceChanged
		}
		current = append(current, fact)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	if len(current) != len(ids) {
		return ErrRegressionEvidenceUnavailable
	}
	// An archive may depend on a historical release checkpoint. Its signed
	// reference must still be independently reconstructible when selected.
	var checkpoints []casework.BusinessCheckpoint
	for _, checkpoint := range frozen.Checkpoints {
		if ids[checkpoint.Event] {
			checkpoints = append(checkpoints, checkpoint)
		}
	}
	if len(checkpoints) != 0 {
		found, err := caseCheckpoints(ctx, tx, current)
		if err != nil {
			return err
		}
		for _, wanted := range checkpoints {
			if !slices.Contains(found, wanted) {
				return ErrRegressionEvidenceUnavailable
			}
		}
	}
	return s.verifyRegressionEdges(ctx, tx, expected, edges)
}

func (s *Store) verifyRegressionEdges(ctx context.Context, tx *sql.Tx, facts map[string]casework.Fact, edges []casework.Edge) error {
	if len(edges) == 0 {
		return nil
	}
	wanted := make(map[string]string, len(edges))
	var origins []string
	for _, edge := range edges {
		if prior, ok := wanted[edge.Origin]; ok && prior != edge.Destination {
			return ErrRegressionEvidenceChanged
		}
		if _, ok := wanted[edge.Origin]; !ok {
			origins = append(origins, edge.Origin)
		}
		wanted[edge.Origin] = edge.Destination
	}
	encoded, err := json.Marshal(origins)
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT h.origin_event,h.redeemed_event,h.node_id,h.destination
 FROM json_each(?) j CROSS JOIN workflow_handoffs h ON h.origin_event=j.value
 JOIN event_evidence a ON a.event_id=h.origin_event AND a.node_id=h.node_id AND a.sealed<>''
 JOIN event_evidence z ON z.event_id=h.redeemed_event AND z.node_id=h.node_id AND z.sealed<>''
 WHERE NOT EXISTS(SELECT 1 FROM workflow_handoff_revocations r WHERE r.origin_event=h.origin_event)`, string(encoded))
	if err != nil {
		return err
	}
	defer rows.Close()
	var candidates []handoffInvestigationCandidate
	for rows.Next() {
		var candidate handoffInvestigationCandidate
		var protocol string
		if err := rows.Scan(&candidate.origin, &candidate.destination, &candidate.node, &protocol); err != nil {
			return err
		}
		if wanted[candidate.origin] != candidate.destination || facts[candidate.destination].Protocol != protocol {
			return ErrRegressionEvidenceChanged
		}
		candidates = append(candidates, candidate)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	if len(candidates) != len(wanted) {
		return ErrRegressionEvidenceUnavailable
	}
	supported, err := s.currentHandoffSupport(ctx, tx, candidates)
	if errors.Is(err, ErrWorkflowInvestigationAuthority) {
		return ErrRegressionEvidenceUnavailable
	}
	if err != nil {
		return err
	}
	for _, candidate := range candidates {
		if !supported[candidate.origin] {
			return ErrRegressionEvidenceChanged
		}
	}
	return nil
}
