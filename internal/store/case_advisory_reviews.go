package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
)

const caseAdvisoryReviewSchema = `
CREATE TABLE IF NOT EXISTS investigation_case_advisory_evidence (
 case_id TEXT NOT NULL, sample_id TEXT NOT NULL, event_id TEXT NOT NULL,
 observed_ms INTEGER NOT NULL CHECK(observed_ms>0),
 PRIMARY KEY(case_id,sample_id,event_id),
 FOREIGN KEY(case_id,sample_id,event_id)
   REFERENCES investigation_case_advisory_events(case_id,sample_id,event_id)
);
CREATE TABLE IF NOT EXISTS investigation_case_advisory_reviews (
 case_id TEXT NOT NULL, sample_id TEXT NOT NULL, operation_id TEXT NOT NULL,
 revision INTEGER NOT NULL CHECK(revision>0), request_sha256 TEXT NOT NULL,
 round_id TEXT NOT NULL, receipt TEXT NOT NULL,
 PRIMARY KEY(case_id,sample_id,operation_id), UNIQUE(case_id,sample_id,revision),
 FOREIGN KEY(case_id,sample_id) REFERENCES investigation_case_advisories(case_id,sample_id)
);
CREATE UNIQUE INDEX IF NOT EXISTS case_advisory_review_round
 ON investigation_case_advisory_reviews(case_id,sample_id,round_id) WHERE round_id<>'';
`

func rememberAdvisoryEvidence(ctx context.Context, tx *sql.Tx, id, sample string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO investigation_case_advisory_evidence(case_id,sample_id,event_id,observed_ms)
 SELECT a.case_id,a.sample_id,a.event_id,CAST(e.created*1000 AS INTEGER)
 FROM investigation_case_advisory_events a JOIN events e ON e.id=a.event_id
 WHERE a.case_id=? AND a.sample_id=? AND e.created>=0.001
 ON CONFLICT(case_id,sample_id,event_id) DO NOTHING`, id, sample)
	return err
}

func (value *Store) CaseAdvisoryHistory(ctx context.Context, id, sample string) (casework.AdvisoryHistory, error) {
	var history casework.AdvisoryHistory
	err := value.Write(ctx, func(tx *sql.Tx) error {
		var err error
		history, err = loadCaseAdvisoryHistory(ctx, tx, id, sample)
		if err != nil {
			return err
		}
		if err := rememberAdvisoryEvidence(ctx, tx, id, sample); err != nil {
			return err
		}
		return value.Audit(ctx, tx, "case_advisory_history_read", map[string]any{
			"case_id": id, "sample_id": sample, "revision": history.Revision,
		})
	})
	return history, err
}

func loadCaseAdvisoryHistory(ctx context.Context, tx *sql.Tx, id, sample string) (casework.AdvisoryHistory, error) {
	history := casework.AdvisoryHistory{Version: casework.AdvisoryHistoryVersion,
		Original: casework.AdvisoryGroup{ID: sample}, Reviews: []casework.AdvisoryReview{},
		Retractions: map[string]string{}}
	if err := loadCaseAdvisory(ctx, tx, id, &history.Original); err != nil {
		return history, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT receipt FROM investigation_case_advisory_reviews
 WHERE case_id=? AND sample_id=? ORDER BY revision`, id, sample)
	if err != nil {
		return history, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		var review casework.AdvisoryReview
		if err := rows.Scan(&raw); err != nil {
			return history, err
		}
		if err := json.Unmarshal([]byte(raw), &review); err != nil {
			return history, err
		}
		if review.Revision != len(history.Reviews)+1 {
			return history, errors.New("noncontinuous advisory review history")
		}
		switch review.Action {
		case "reevaluate":
			if review.Result == nil || review.Provenance == nil {
				return history, errors.New("incomplete advisory review receipt")
			}
		case "retract":
			if review.Target == "" {
				return history, errors.New("advisory retraction without a target")
			}
		default:
			return history, errors.New("unknown advisory review action")
		}
		history.Reviews = append(history.Reviews, review)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return history, err
	}
	history.Evidence, err = caseAdvisoryEvidence(ctx, tx, id, sample)
	if err == nil {
		applyAdvisoryHistory(&history)
	}
	return history, err
}

func applyAdvisoryHistory(history *casework.AdvisoryHistory) {
	history.Current = casework.AdvisoryConclusion{ID: history.Original.ID, Classification: history.Original.Result.Classification}
	for _, review := range history.Reviews {
		switch review.Action {
		case "reevaluate":
			history.Current = casework.AdvisoryConclusion{ID: review.ID, Classification: review.Result.Classification}
		case "retract":
			history.Retractions[review.Target] = review.ID
		}
	}
	history.Revision = len(history.Reviews)
	if retractedBy := history.Retractions[history.Current.ID]; retractedBy != "" {
		history.Current.Classification, history.Current.RetractedBy = "retracted", retractedBy
	}
}

func caseAdvisoryEvidence(ctx context.Context, tx *sql.Tx, id, sample string) ([]casework.AdvisoryEvidence, error) {
	rows, err := tx.QueryContext(ctx, `SELECT a.event_id,COALESCE(r.observed_ms,CAST(e.created*1000 AS INTEGER),0),
 e.id IS NOT NULL, v.event_id IS NOT NULL
 FROM investigation_case_advisory_events a
 LEFT JOIN investigation_case_advisory_evidence r ON r.case_id=a.case_id AND r.sample_id=a.sample_id AND r.event_id=a.event_id
 LEFT JOIN events e ON e.id=a.event_id LEFT JOIN event_evidence v ON v.event_id=a.event_id
 WHERE a.case_id=? AND a.sample_id=? ORDER BY a.event_id`, id, sample)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	evidence := []casework.AdvisoryEvidence{}
	for rows.Next() {
		item := casework.AdvisoryEvidence{Retention: "derived_only", Excerpt: "unavailable"}
		var event, excerpt bool
		if err := rows.Scan(&item.Event, &item.Observed, &event, &excerpt); err != nil {
			return nil, err
		}
		if item.Observed < 0 {
			item.Observed = 0
		}
		if event {
			item.Retention = "retained_event"
		}
		if excerpt {
			item.Excerpt = "retained_sealed"
		}
		evidence = append(evidence, item)
	}
	return evidence, rows.Err()
}

func (value *Store) ReviewCaseAdvisory(ctx context.Context, id, sample string, input casework.AdvisoryReviewInput) (casework.AdvisoryReview, error) {
	review := casework.AdvisoryReview{ID: input.Operation, Action: input.Action, Target: input.Target, Reason: input.Reason}
	if !input.Valid() {
		return review, casework.ErrAdvisoryInput
	}
	if input.Catalog != nil {
		catalog := *input.Catalog
		catalog.Published = catalog.Published.UTC()
		input.Catalog = &catalog
	}
	request, err := json.Marshal(input)
	if err != nil {
		return review, err
	}
	key := sha256.Sum256(request)
	fingerprint := hex.EncodeToString(key[:])
	err = value.Write(ctx, func(tx *sql.Tx) error {
		var previousHash, receipt string
		err := tx.QueryRowContext(ctx, `SELECT request_sha256,receipt FROM investigation_case_advisory_reviews
 WHERE case_id=? AND sample_id=? AND operation_id=?`, id, sample, input.Operation).Scan(&previousHash, &receipt)
		if err == nil {
			if fingerprint != previousHash {
				return ErrStateConflict
			}
			return json.Unmarshal([]byte(receipt), &review)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		history, err := loadCaseAdvisoryHistory(ctx, tx, id, sample)
		if err != nil {
			return err
		}
		if history.Revision != *input.Expected {
			return ErrStateConflict
		}
		if history.Revision == casework.MaxAdvisoryReviews {
			return ErrOperationCapacity
		}
		if err := rememberAdvisoryEvidence(ctx, tx, id, sample); err != nil {
			return err
		}
		review.Revision = history.Revision + 1
		review.Recorded = time.Now().UTC()
		review.Evidence = history.Evidence
		round, err := prepareAdvisoryReview(ctx, tx, id, sample, input, history, &review)
		if err != nil {
			return err
		}
		return value.storeAdvisoryReview(ctx, tx, id, sample, fingerprint, round, review)
	})
	return review, err
}

func prepareAdvisoryReview(ctx context.Context, tx *sql.Tx, id, sample string, input casework.AdvisoryReviewInput, history casework.AdvisoryHistory, review *casework.AdvisoryReview) (string, error) {
	if input.Action == "retract" {
		classification := ""
		if input.Target == history.Original.ID {
			classification = history.Original.Result.Classification
		}
		for _, previous := range history.Reviews {
			if previous.ID == input.Target && previous.Result != nil {
				classification = previous.Result.Classification
				break
			}
		}
		if classification != "known_advisory_candidate" || history.Retractions[input.Target] != "" {
			return "", ErrStateConflict
		}
		return "", nil
	}
	catalog := *input.Catalog
	if catalog.Published.After(review.Recorded) {
		return "", casework.ErrAdvisoryInput
	}
	result, provenance, round, err := casework.CheckAdvisoryCatalog(history.Original.Fact, catalog)
	if err != nil {
		return "", err
	}
	var duplicate bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM investigation_case_advisory_reviews
 WHERE case_id=? AND sample_id=? AND round_id=?)`, id, sample, round).Scan(&duplicate)
	if err != nil {
		return "", err
	}
	if duplicate {
		return "", ErrStateConflict
	}
	review.Result, review.Provenance = &result, &provenance
	review.FirstObserved, review.Publication = casework.AdvisoryPublication(review.Evidence, catalog.Published)
	return round, nil
}

func (value *Store) storeAdvisoryReview(ctx context.Context, tx *sql.Tx, id, sample, fingerprint, round string, review casework.AdvisoryReview) error {
	raw, err := json.Marshal(review)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO investigation_case_advisory_reviews(case_id,sample_id,operation_id,revision,request_sha256,round_id,receipt)
 VALUES(?,?,?,?,?,?,?)`, id, sample, review.ID, review.Revision, fingerprint, round, string(raw))
	if err != nil {
		return err
	}
	receiptHash := sha256.Sum256(raw)
	detail := map[string]any{"case_id": id, "sample_id": sample, "operation_id": review.ID, "revision": review.Revision,
		"receipt_sha256": hex.EncodeToString(receiptHash[:])}
	if review.Result != nil {
		detail["catalog_sha256"] = review.Result.Digest
		detail["catalog_source"] = review.Provenance.Source
		detail["catalog_version"] = review.Provenance.Version
		detail["classification"] = review.Result.Classification
	} else {
		detail["target_id"] = review.Target
		detail["reason"] = review.Reason
	}
	return value.Audit(ctx, tx, "case_advisory_"+review.Action, detail)
}
