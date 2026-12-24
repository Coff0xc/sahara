package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
)

const (
	maxCaseAdvisoryGroups = 128
	maxCaseAdvisoryEvents = 128
)

func (value *Store) ObserveCaseAdvisory(ctx context.Context, id, event string, input casework.AdvisoryInput) (casework.AdvisoryGroup, bool, error) {
	result, err := casework.MatchAdvisories(input)
	if err != nil {
		return casework.AdvisoryGroup{}, false, err
	}
	sampleID, err := casework.AdvisorySampleID(input.Fact, result)
	if err != nil {
		return casework.AdvisoryGroup{}, false, err
	}
	sample := casework.AdvisoryGroup{ID: sampleID, Fact: input.Fact, Result: result}
	var duplicate bool
	err = value.Write(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM investigation_case_advisory_events WHERE case_id=? AND sample_id=? AND event_id=?
 )`, id, sampleID, event).Scan(&duplicate)
		if err != nil {
			return err
		}
		if !duplicate {
			snapshot, err := caseSnapshot(ctx, tx, id)
			if err != nil {
				return err
			}
			if !slices.ContainsFunc(snapshot.Facts, func(fact casework.Fact) bool { return fact.ID == event }) {
				return ErrOperationMissing
			}
			if err := value.storeCaseAdvisory(ctx, tx, id, event, sample); err != nil {
				return err
			}
		}
		return loadCaseAdvisory(ctx, tx, id, &sample)
	})
	return sample, duplicate, err
}

func (value *Store) storeCaseAdvisory(ctx context.Context, tx *sql.Tx, id, event string, sample casework.AdvisoryGroup) error {
	var exists bool
	var groups, events int
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM investigation_case_advisories WHERE case_id=?1 AND sample_id=?2
 ),(SELECT count(*) FROM investigation_case_advisories WHERE case_id=?1),
 (SELECT count(*) FROM investigation_case_advisory_events WHERE case_id=?1 AND sample_id=?2)`, id, sample.ID).
		Scan(&exists, &groups, &events)
	if err != nil {
		return err
	}
	if (!exists && groups >= maxCaseAdvisoryGroups) || events >= maxCaseAdvisoryEvents {
		return ErrOperationCapacity
	}
	now := time.Now().UnixMilli()
	payload, err := json.Marshal(sample)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO investigation_case_advisories(case_id,sample_id,classification,payload,first_ms,last_ms)
 VALUES(?,?,?,?,?,?) ON CONFLICT(case_id,sample_id) DO UPDATE SET last_ms=excluded.last_ms`, id, sample.ID, sample.Result.Classification, string(payload), now, now)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO investigation_case_advisory_events(case_id,sample_id,event_id) VALUES(?,?,?)`, id, sample.ID, event); err != nil {
		return err
	}
	if err := rememberAdvisoryEvidence(ctx, tx, id, sample.ID); err != nil {
		return err
	}
	return value.Audit(ctx, tx, "case_advisory_observed", map[string]any{"case_id": id, "event_id": event, "sample_id": sample.ID,
		"catalog_sha256": sample.Result.Digest, "classification": sample.Result.Classification})
}

func loadCaseAdvisory(ctx context.Context, tx *sql.Tx, id string, sample *casework.AdvisoryGroup) error {
	var raw string
	var first, last int64
	err := tx.QueryRowContext(ctx, `SELECT payload,first_ms,last_ms FROM investigation_case_advisories WHERE case_id=? AND sample_id=?`, id, sample.ID).
		Scan(&raw, &first, &last)
	if err != nil {
		return caseMissing(err)
	}
	if err := json.Unmarshal([]byte(raw), sample); err != nil {
		return err
	}
	sample.First, sample.Last = first, last
	sample.Events = []string{}
	rows, err := tx.QueryContext(ctx, `SELECT event_id FROM investigation_case_advisory_events WHERE case_id=? AND sample_id=? ORDER BY event_id`,
		id, sample.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var event string
		if err := rows.Scan(&event); err != nil {
			return err
		}
		sample.Events = append(sample.Events, event)
	}
	return rows.Err()
}

func (value *Store) CaseAdvisories(ctx context.Context, id, classification string) ([]casework.AdvisoryGroup, error) {
	items := []casework.AdvisoryGroup{}
	err := value.Read(ctx, func(tx *sql.Tx) error {
		var present bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM investigation_cases WHERE id=?)`, id).Scan(&present)
		if err != nil {
			return err
		}
		if !present {
			return ErrOperationMissing
		}
		rows, err := tx.QueryContext(ctx, `SELECT sample_id FROM investigation_case_advisories WHERE case_id=? AND
 (?='' OR classification=?) ORDER BY last_ms DESC,sample_id LIMIT ?`, id, classification, classification, maxCaseAdvisoryGroups)
		if err != nil {
			return err
		}
		ids := []string{}
		for rows.Next() {
			var sample string
			if err := rows.Scan(&sample); err != nil {
				return errors.Join(err, rows.Close())
			}
			ids = append(ids, sample)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for _, sample := range ids {
			group := casework.AdvisoryGroup{ID: sample}
			if err := loadCaseAdvisory(ctx, tx, id, &group); err != nil {
				return err
			}
			items = append(items, group)
		}
		return nil
	})
	return items, err
}
