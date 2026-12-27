package store

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestCaseAssignmentConcurrencyAndAuditRollback(t *testing.T) {
	ctx := WithActor(t.Context(), "operator:fixture", "analyst", "session")
	db, err := Open(ctx, filepath.Join(t.TempDir(), "control.db"), strings.Repeat("x", 48))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	id := uuid.NewString()
	if _, err = db.DB.Exec(`INSERT INTO investigation_cases(id,anchor_event,anchor_session,revision,created_ms) VALUES(?,?,?,1,100)`,
		id, uuid.NewString(), uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	check := func(context.Context, string) error { return nil }
	claim := func() AssignmentInput {
		return AssignmentInput{Operation: uuid.NewString(), Expected: new(0), Action: "claim"}
	}
	if _, err = db.ChangeAssignment(t.Context(), id, claim(), check); !errors.Is(err, ErrAssignmentActor) {
		t.Fatal("missing trusted actor accepted")
	}
	if _, err = db.ChangeAssignment(WithActor(ctx, "operator:fixture", "auditor", "session"), id, claim(), check); !errors.Is(err, ErrAssignmentActor) {
		t.Fatal("wrong role accepted")
	}
	if _, err = db.ChangeAssignment(ctx, id, claim(), func(context.Context, string) error { return ErrAssignmentActor }); !errors.Is(err, ErrAssignmentActor) {
		t.Fatal("expired actor accepted")
	}
	start := make(chan struct{})
	outcomes := make(chan error, 8)
	for range cap(outcomes) {
		go func() {
			<-start
			_, err := db.ChangeAssignment(ctx, id, claim(), check)
			outcomes <- err
		}()
	}
	close(start)
	winners := 0
	for range cap(outcomes) {
		err := <-outcomes
		if err == nil {
			winners++
		} else if !errors.Is(err, ErrStateConflict) {
			t.Fatal(err)
		}
	}
	if winners != 1 {
		t.Fatalf("simultaneous claim winners: %d", winners)
	}
	if _, err = db.DB.Exec(`CREATE TRIGGER reject_case_audit BEFORE INSERT ON audit BEGIN SELECT RAISE(ABORT,'fixture'); END;`); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ChangeAssignment(ctx, id, AssignmentInput{Operation: uuid.NewString(), Expected: new(1), Action: "close"}, check); err == nil {
		t.Fatal("committed without audit")
	}
	after, err := db.AssignmentHistory(ctx, id, 0, 10)
	if err != nil || after.Current.Version != 1 || after.Current.Status != "open" || len(after.Items) != 1 || after.Current.Owner != "fixture" {
		t.Fatalf("assignment changed after rollback: %+v %v", after, err)
	}
	// Simulate the final available revision without writing 512 test records.
	if _, err = db.DB.Exec("UPDATE investigation_case_assignments SET version=? WHERE case_id=?", MaxCaseAssignments, id); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ChangeAssignment(ctx, id, AssignmentInput{Operation: uuid.NewString(), Expected: new(MaxCaseAssignments), Action: "close"}, check); !errors.Is(err, ErrOperationCapacity) {
		t.Fatal(err)
	}
}
