package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/workflow"
)

type countingInvestigationReader struct {
	*sql.Tx
	queries int
}

func (r *countingInvestigationReader) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	r.queries++
	return r.Tx.QueryRowContext(ctx, query, args...)
}

func (r *countingInvestigationReader) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	r.queries++
	return r.Tx.QueryContext(ctx, query, args...)
}

func TestBatchedInvestigationSupportUsesBoundedQueries(t *testing.T) {
	const size = 2048
	for _, recorded := range []int{0, 16, 512} {
		t.Run(fmt.Sprintf("recorded-%d", recorded), func(t *testing.T) {
			s, _ := searchFixture(t)
			ctx := t.Context()
			var candidates []handoffInvestigationCandidate
			truth := map[string]bool{}
			if err := s.Write(ctx, func(tx *sql.Tx) error {
				if err := s.ensureInvestigations(ctx, tx); err != nil {
					return err
				}
				for i := 0; i < size; i++ {
					c := handoffInvestigationCandidate{fmt.Sprintf("origin-%04d", i), fmt.Sprintf("receipt-%04d", i), "node-01"}
					candidates = append(candidates, c)
					truth[c.origin] = true // legacy references have no investigation.
					if i >= recorded {
						continue
					}
					r := WorkflowInvestigationRevision{OriginEvent: c.origin, Generation: 1, NodeID: c.node}
					if err := s.appendInvestigation(ctx, tx, r, "missing", "destination_missing", 100); err != nil {
						return err
					}
					truth[c.origin] = false
					if i%4 == 0 {
						continue // independently declared missing case.
					}
					r, err := s.verifiedInvestigationHead(ctx, tx, c.origin, 1)
					if err != nil {
						return err
					}
					r.DestinationEvent = c.destination
					if i%4 == 3 {
						r.DestinationEvent += "-different"
					}
					if err := s.appendInvestigation(ctx, tx, r, "confirmed", "evidence_supplemented", 101); err != nil {
						return err
					}
					if i%4 == 1 {
						truth[c.origin] = true
					}
					if i == 13 {
						// A second generation has an independent signed history.
						// Losing that entire group must not promote the other one.
						r := WorkflowInvestigationRevision{OriginEvent: c.origin, Generation: 2, NodeID: c.node}
						if err := s.appendInvestigation(ctx, tx, r, "missing", "destination_missing", 103); err != nil {
							return err
						}
					}
					if i%4 == 2 {
						r, err = s.verifiedInvestigationHead(ctx, tx, c.origin, 1)
						if err != nil {
							return err
						}
						if err := s.appendInvestigation(ctx, tx, r, "review", "evidence_withdrawn", 102); err != nil {
							return err
						}
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if recorded > 8 {
				// Remove a signed successor, leaving the previously confirmed
				// row intact. The batch must catch the incomplete group.
				searchExec(t, s, "DELETE FROM workflow_investigation_revisions WHERE origin_event='origin-0006' AND revision=3")
				// Modify a different confirmed materialization without changing
				// its audit receipt. It must no longer support a relationship.
				searchExec(t, s, "UPDATE workflow_investigation_revisions SET reason='modified' WHERE origin_event='origin-0005' AND revision=2")
				truth["origin-0005"] = false
				// A complete missing materialization still has a signed opaque
				// origin commitment and cannot fall back to legacy semantics.
				searchExec(t, s, "DELETE FROM workflow_investigation_revisions WHERE origin_event='origin-0009'")
				truth["origin-0009"] = false
				searchExec(t, s, "DELETE FROM workflow_investigation_revisions WHERE origin_event='origin-0013' AND generation=2")
				truth["origin-0013"] = false
			}
			if err := s.Read(ctx, func(tx *sql.Tx) error {
				reader := &countingInvestigationReader{Tx: tx}
				actual, err := s.currentHandoffSupport(ctx, reader, candidates)
				if err != nil {
					return err
				}
				if reader.queries > 4 || !reflect.DeepEqual(actual, truth) {
					t.Fatalf("batch differs from declared truth or exceeds query bound: %d queries; %d results", reader.queries, len(actual))
				}
				t.Logf("%d candidate edges, %d recorded groups, %d SQL reads", size, recorded, reader.queries)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestWorkflowTimelineInvestigationWithdrawalIncremental(t *testing.T) {
	f := investigationLab(t)
	ctx := t.Context()
	f.issue()
	f.redeem(true)
	searchExec(t, f.Store, `WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<20)
 INSERT INTO sessions(id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets)
 SELECT printf('unrelated-%02d',i),'node-01-http',printf('other-%02d',i),'fixture','http',1,1,1,'observed',0,'unknown','[]','','','[]' FROM n;
 INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 SELECT id||'-open',id,1,1,'job_open','GET','["job_offered"]','observed',0,'{}' FROM sessions WHERE id LIKE 'unrelated-%'`)
	before, err := f.WorkflowTimeline(ctx, -1)
	if err != nil || len(before.rows) != 21 {
		t.Fatal("initial merged task and 20 independent tasks", err, before)
	}
	history := f.history("destination_missing", "evidence_supplemented")
	if err := f.WithdrawWorkflowEvidence(ctx, f.h.Origin, 1, time.Unix(110, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WorkflowTimeline(ctx, before.generation); !errors.Is(err, ErrTimelineChanged) {
		t.Fatal("old timeline watermark remained current", err)
	}
	after, err := f.WorkflowTimeline(ctx, -1)
	if err != nil || !after.incremental || after.reprojected != 2 || len(after.rows) != 22 {
		t.Fatal("withdrawal did not locally split the affected component", err, after)
	}
	unchanged := map[string]workflowListRow{}
	for _, row := range before.rows {
		if len(row.members) == 0 {
			unchanged[row.item.Session] = row
		}
	}
	for _, row := range after.rows {
		if original, ok := unchanged[row.item.Session]; ok && !reflect.DeepEqual(original, row) {
			t.Fatal("withdrawal changed unrelated task", row.item.Session)
		}
	}
	var full []workflow.Task
	if err := f.Read(ctx, func(tx *sql.Tx) error {
		full, err = f.WorkflowTasksTx(ctx, tx, "")
		if err != nil {
			return err
		}
		links, err := f.CurrentHandoffLinks(ctx, tx, f.source.SessionID)
		if err != nil || len(links) != 0 {
			t.Fatal("withdrawn evidence still exposed as current link", links, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ref, err := projectTimeline(ctx, full, after.generation)
	if err != nil || !reflect.DeepEqual(ref.rows, after.rows) {
		t.Fatal("incremental output differs from complete current reconstruction", err)
	}
	var source, destination bool
	for _, task := range full {
		if slices.Contains(task.Sessions, f.source.SessionID) {
			source = task.ID == f.source.SessionID && len(task.Sessions) == 1 && slices.Contains(task.Gaps, "investigation_review_required") && task.Stages[workflow.Handoff] != "observed"
		}
		if slices.Contains(task.Sessions, f.receipt.SessionID) {
			destination = len(task.Sessions) == 1 && task.ID == "" && slices.Contains(task.Gaps, "origin_unavailable")
		}
	}
	if !source || !destination {
		t.Fatal("independent expected split and evidence gaps not observed")
	}
	oldPoint, err := f.WorkflowInvestigationAt(ctx, f.h.Origin, 1, history[1].Watermark, 111)
	if err != nil || oldPoint.Decision == nil || oldPoint.Decision.Status != "confirmed" {
		t.Fatal("withdrawal overwrote prior knowledge", oldPoint, err)
	}
}
