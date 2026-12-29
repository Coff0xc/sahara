package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"slices"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/google/uuid"
)

// A merge adds explicit, reversible review references. It must never
// promote a manual link into a verified handoff or change the other case.
type GroupReview struct {
	Source  string `json:"source_case"`
	Action  string `json:"action"`
	Reason  string `json:"reason"`
	Digest  string `json:"preview_sha256,omitempty"`
	Confirm bool   `json:"confirm"`
}

func (g GroupReview) Valid(id string) bool {
	if !casework.ValidID(id) || !casework.ValidID(g.Source) || id == g.Source || g.Confirm != (g.Digest != "") || len(g.Digest) > 64 {
		return false
	}
	return g.Action == "merge" && slices.Contains([]string{"material_overlap", "corroborated_sequence", "possible_common_context"}, g.Reason) ||
		g.Action == "split" && slices.Contains([]string{"shared_infrastructure", "independent_activity", "insufficient_evidence"}, g.Reason)
}

type GroupPreview struct {
	Facts          []casework.Fact `json:"preview_facts,omitempty"`
	Revision       int             `json:"revision"`
	SourceRevision int             `json:"source_revision"`
	Digest         string          `json:"preview_sha256"`
	Blocked        string          `json:"blocked,omitempty"`
	Overlap        int             `json:"overlap"`
	Changes        []string        `json:"changes"`
	Hidden         int             `json:"hidden"`
	Gaps           []casework.Gap  `json:"source_gaps"`
	Applied        bool            `json:"applied"`
}

func (s *Store) ReviewCaseGroup(ctx context.Context, id string, g GroupReview) (GroupPreview, error) {
	var preview GroupPreview
	if !g.Valid(id) {
		return preview, ErrStateConflict
	}
	err := s.Write(ctx, func(tx *sql.Tx) error {
		target, err := caseSnapshot(ctx, tx, id)
		if err != nil {
			return err
		}
		source, err := caseSnapshot(ctx, tx, g.Source)
		if err != nil {
			return err
		}
		preview = GroupPreview{Revision: target.Case.Revision, SourceRevision: source.Case.Revision, Gaps: source.Gaps, Changes: []string{}}
		raw, err := json.Marshal([]any{target, source, g.Action, g.Reason})
		if err != nil {
			return err
		}
		hash := sha256.Sum256(raw)
		preview.Digest = hex.EncodeToString(hash[:])
		if g.Confirm && preview.Digest != g.Digest {
			return ErrStateConflict
		}

		active := activeCaseAssociations(target.Reviews)
		var changes []CaseReviewInput
		if g.Action == "merge" {
			existing := map[string]bool{target.Case.Anchor: true}
			for _, fact := range target.Facts {
				existing[fact.ID] = true
			}
			for _, event := range active {
				existing[event] = true
			}
			for _, gap := range append(slices.Clone(target.Gaps), source.Gaps...) {
				if slices.Contains([]string{"handoff_inconsistent", "anchor_missing", "event_limit", "graph_limit"}, gap.Code) {
					preview.Blocked = gap.Code
					break
				}
			}
			for _, fact := range source.Facts {
				if existing[fact.ID] {
					preview.Overlap++
					continue
				}
				changes = append(changes, CaseReviewInput{Action: "associate", Event: fact.ID, Reason: g.Reason})
				preview.Changes = append(preview.Changes, fact.ID)
				preview.Facts = append(preview.Facts, fact)
			}
			// Leave room for withdrawing every reference created by the group.
			if len(target.Reviews)+len(active)+2*len(changes) > casework.MaxRevisions {
				preview.Blocked = "revision_limit"
			}
		} else {
			rows, err := tx.QueryContext(ctx, `SELECT operation_id FROM investigation_case_reviews
 WHERE case_id=? AND json_extract(request,'$.source_case')=? ORDER BY revision`, id, g.Source)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var op string
				if err := rows.Scan(&op); err != nil {
					return err
				}
				event := active[op]
				if event == "" {
					continue
				}
				preview.Changes = append(preview.Changes, event)
				changes = append(changes, CaseReviewInput{Action: "withdraw", Withdraws: op, Reason: g.Reason})
				if j := slices.IndexFunc(target.Related, func(f casework.Fact) bool { return f.ID == event }); j >= 0 {
					preview.Facts = append(preview.Facts, target.Related[j])
					preview.Hidden++
				}
			}
			if err := rows.Err(); err != nil {
				return err
			}
			if len(target.Reviews)+len(changes) > casework.MaxRevisions {
				preview.Blocked = "revision_limit"
			}
		}
		if len(changes) == 0 {
			preview.Blocked = "no_changes"
		}
		if g.Confirm {
			if preview.Blocked != "" {
				return ErrStateConflict
			}
			record := target.Case
			for _, input := range changes {
				input.Operation, input.Expected = uuid.NewString(), record.Revision
				request, err := json.Marshal(struct {
					CaseReviewInput
					Source string `json:"source_case"`
				}{input, g.Source})
				if err != nil {
					return err
				}
				receipt := casework.Review{ID: input.Operation, Action: input.Action, Event: input.Event, Reason: input.Reason, Withdraws: input.Withdraws}
				if err := s.appendCaseReview(ctx, tx, record, input, request, &receipt); err != nil {
					return err
				}
				record.Revision = receipt.Revision
			}
			preview.Facts = nil
			preview.Revision, preview.Applied = record.Revision, true
		}
		return s.Audit(ctx, tx, "case_group_review", map[string]any{"case_id": id, "source_case": g.Source, "action": g.Action, "applied": preview.Applied, "revision": preview.Revision, "count": len(changes), "preview_sha256": preview.Digest})
	})
	return preview, err
}
