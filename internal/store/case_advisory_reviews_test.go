package store

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/google/uuid"
)

func TestCaseAdvisoryReviewMigratesSchema20WithoutInventingObservationTime(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "control.db")
	auditKey := strings.Repeat("a", 48)
	state, err := Open(ctx, path, auditKey)
	if err != nil {
		t.Fatal(err)
	}
	caseID, anchor, session := uuid.NewString(), uuid.NewString(), uuid.NewString()
	fact := casework.InventoryFact{Product: "synthetic/catalog", Version: "2.1", Behavior: "read_only"}
	result, err := casework.MatchAdvisories(casework.AdvisoryInput{CatalogVersion: "schema20", Fact: fact})
	if err != nil {
		t.Fatal(err)
	}
	sampleID, err := casework.AdvisorySampleID(fact, result)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(casework.AdvisoryGroup{ID: sampleID, Fact: fact, Result: result})
	if err != nil {
		t.Fatal(err)
	}
	err = state.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DROP TABLE investigation_case_advisory_reviews;
 DROP TABLE investigation_case_advisory_evidence; PRAGMA user_version=20`)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO investigation_cases(id,anchor_event,anchor_session,revision,created_ms)
 VALUES(?,?,?,1,1800000000000)`, caseID, anchor, session)
		if err != nil {
			return err
		}
		// The old group only has the time the analyst grouped it. Its source
		// event has already expired and never had separate time provenance.
		_, err = tx.ExecContext(ctx, `INSERT INTO investigation_case_advisories(case_id,sample_id,classification,payload,first_ms,last_ms)
 VALUES(?,?,?,?,1800000000000,1800000000000)`, caseID, sampleID, result.Classification, string(raw))
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO investigation_case_advisory_events(case_id,sample_id,event_id)
 VALUES(?,?,?)`, caseID, sampleID, anchor)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := state.Close(); err != nil {
		t.Fatal(err)
	}
	state, err = Open(ctx, path, auditKey)
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	var schema int
	if err := state.DB.QueryRow("PRAGMA user_version").Scan(&schema); err != nil || schema != SchemaVersion {
		t.Fatalf("unexpected schema %d: %v", schema, err)
	}
	review, err := state.ReviewCaseAdvisory(ctx, caseID, sampleID, casework.AdvisoryReviewInput{Operation: uuid.NewString(),
		Expected: new(0), Action: "reevaluate", Catalog: &casework.AdvisoryCatalog{Source: "cve", SourceRef: "synthetic-feed",
			Version: "schema21", Published: time.Date(2025, 2, 1, 0, 0, 0, 0, time.UTC)}})
	if err != nil || review.Publication != "unknown" || review.FirstObserved != 0 || review.Revision != 1 ||
		len(review.Evidence) != 1 || review.Evidence[0].Retention != "derived_only" || review.Evidence[0].Observed != 0 {
		t.Fatalf("migrated review invented missing historical context: %+v %v", review, err)
	}
	history, err := state.CaseAdvisoryHistory(ctx, caseID, sampleID)
	if err != nil || history.Original.First != 1800000000000 || history.Original.Result.Classification != "unclassified" ||
		history.Current.ID != review.ID || len(history.Reviews) != 1 {
		t.Fatalf("schema-20 history not preserved: %+v %v", history, err)
	}
	if valid, err := state.VerifyAudit(ctx); err != nil || !valid {
		t.Fatalf("migrated audit chain: %t %v", valid, err)
	}
}
