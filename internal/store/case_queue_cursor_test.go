package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestCaseQueueCursorAtCapacity(t *testing.T) {
	ctx := WithActor(t.Context(), "operator:alpha", "analyst", "one")
	db, err := Open(ctx, filepath.Join(t.TempDir(), "control.db"), strings.Repeat("x", 48))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// The two input indexes interleave at every page. Deliberately make
	// timestamp runs much longer than a page and cross a run mid-page.
	_, err = db.DB.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<10000)
        INSERT INTO investigation_cases(id,anchor_event,anchor_session,revision,created_ms)
        SELECT printf('00000000-0000-4000-8000-%012d',i),printf('a%012d',i),'abc',1,
            CASE WHEN i%3=0 THEN 0 ELSE 100000-(i-1)/3337 END FROM n;
        INSERT INTO investigation_case_assignments(case_id,version,owner,status,updated_ms)
        SELECT id,1,'alpha','open',100000-(rowid-1)/3337 FROM investigation_cases WHERE created_ms=0;`)
	if err != nil {
		t.Fatal(err)
	}
	for _, back := range []bool{false, true} {
		for _, tie := range []bool{false, true} {
			q, args := queueRangeSQL("", nil, queueCursor{Updated: 99998, ID: "a", Back: back}, tie, 100, 0)
			rows, err := db.DB.QueryContext(ctx, "EXPLAIN QUERY PLAN "+q, args...)
			if err != nil {
				t.Fatal(err)
			}
			var plan string
			for rows.Next() {
				var i, j, k int
				var detail string
				if err := rows.Scan(&i, &j, &k, &detail); err != nil {
					t.Fatal(err)
				}
				plan += detail + "\n"
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			rows.Close()
			if strings.Contains(q, "OFFSET") || strings.Contains(plan, "TEMP B-TREE") || !strings.Contains(plan, "case_queue_created") || !strings.Contains(plan, "case_queue_modified") || strings.Contains(plan, "SCAN ") {
				t.Fatalf("back=%v tie=%v\n%s", back, tie, plan)
			}
		}
	}
	read := func(cursor string, offset, limit int) CaseQueuePage {
		t.Helper()
		p, err := db.CaseQueue(ctx, QueueFilter{Limit: limit, Cursor: cursor})
		if err != nil || p.Offset != offset || p.Total != maxSiteCases || len(p.Items) != min(limit, maxSiteCases-offset) || (p.NextCursor == "") != (offset+limit >= maxSiteCases) || (p.PrevCursor == "") != (offset == 0) {
			t.Fatalf("offset=%d got=%d rows=%d total=%d err=%v", offset, p.Offset, len(p.Items), p.Total, err)
		}
		for i, item := range p.Items {
			if want := fmt.Sprintf("00000000-0000-4000-8000-%012d", offset+i+1); item.CaseID != want {
				t.Fatalf("got %q want %q", item.CaseID, want)
			}
		}
		return p
	}
	start := time.Now()
	var page CaseQueuePage
	for offset := 0; offset < maxSiteCases; offset += 100 {
		page = read(page.NextCursor, offset, 100)
	}
	for offset := maxSiteCases - 200; offset >= 0; offset -= 100 {
		page = read(page.PrevCursor, offset, 100)
	}
	t.Logf("checked all 10,000 rows forward and 9,900 backward in %v", time.Since(start))
	jump, err := db.CaseQueue(ctx, QueueFilter{Limit: 48, Offset: 9936, Watermark: page.Watermark})
	if err != nil {
		t.Fatal(err)
	}
	tail := read(jump.NextCursor, 9984, 48)
	read(tail.PrevCursor, 9936, 48)
	if _, err := db.CaseQueue(ctx, QueueFilter{Limit: 100, Cursor: page.NextCursor, Site: "other"}); !errors.Is(err, ErrAssignmentInput) {
		t.Fatal("changed site", err)
	}
	if _, err := db.DB.Exec("UPDATE investigation_cases SET revision=revision+1 WHERE rowid=9999"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CaseQueue(ctx, QueueFilter{Limit: 100, Cursor: page.NextCursor}); !errors.Is(err, ErrQueueChanged) {
		t.Fatal("changed evidence", err)
	}
}

func TestCaseQueueCursorReplayAndRollback(t *testing.T) {
	ctx := WithActor(t.Context(), "operator:alpha", "analyst", "one")
	db, err := Open(ctx, filepath.Join(t.TempDir(), "control.db"), strings.Repeat("x", 48))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	id := uuid.NewString()
	if _, err = db.DB.Exec("INSERT INTO investigation_cases VALUES(?,?,?,1,1)", id, uuid.NewString(), uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	page, err := db.CaseQueue(ctx, QueueFilter{Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	claim := AssignmentInput{Operation: uuid.NewString(), Action: "claim", Expected: new(0), Watermark: page.Watermark}
	check := func(context.Context, string) error { return nil }
	if _, err = db.DB.Exec("CREATE TRIGGER case_abort BEFORE INSERT ON audit BEGIN SELECT RAISE(ABORT,'abort'); END;"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ChangeAssignment(ctx, id, claim, check); err == nil {
		t.Fatal("committed despite audit failure")
	}
	if _, err = db.DB.Exec("DROP TRIGGER case_abort"); err != nil {
		t.Fatal(err)
	}
	got, err := db.ChangeAssignment(ctx, id, claim, check)
	if err != nil {
		t.Fatal("rolled back claim changed watermark", err)
	}
	again, err := db.ChangeAssignment(ctx, id, claim, check)
	if err != nil || again != got {
		t.Fatal("retry lost receipt", err)
	}
}
