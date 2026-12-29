package engine

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

// Case 04. Identical source and assignment, separate direct entries and
// separate business editions. No handoff ever connects these two tasks.
func TestBusinessIndependentOrders(t *testing.T) {
	runEnterpriseWorkflow(t, "purchase-review", func(t *testing.T, _, _ string, e *Engine, ref model.Observation, _ job.Object) {
		ctx := t.Context()
		start := e.clock()
		roots := map[string]bool{}
		for _, point := range []struct {
			day         int
			key, number string
		}{{0, "a", "PO-000042"}, {20, "b", "PO-000062"}} {
			w := *e
			w.clock = func() time.Time { return start.AddDate(0, 0, point.day).Add(42 * time.Minute) }
			obs := model.Observation{EventID: uuid.New(), SessionKey: strings.Repeat(point.key, 64), PeerRef: ref.PeerRef, SensorID: ref.SensorID, Transport: "http", Method: "GET", Target: job.Open, Respond: true, WorkflowBundle: ref.WorkflowBundle}
			reply, err := w.Interact(ctx, obs, "synthetic")
			obj, ok := job.ReadObject(reply.Body)
			if err != nil || reply.Status != 200 || !ok || obj.Business == nil || obj.Business.Record == nil || obj.Business.Record.Purchase == nil || obj.Business.Record.Purchase.Number != point.number {
				t.Fatal("different order expected", point.number, reply.Status, err)
			}
			if err := e.Store.Read(ctx, func(tx *sql.Tx) error {
				tasks, err := store.WorkflowTasksTx(ctx, tx, reply.SessionID)
				if err != nil {
					return err
				}
				if len(tasks) != 1 || len(tasks[0].Edges) != 0 || len(tasks[0].Sessions) != 1 || tasks[0].ID == "" || roots[tasks[0].ID] {
					return fmt.Errorf("wrong task for %s", point.number)
				}
				roots[tasks[0].ID] = true
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		}
		if len(roots) != 2 {
			t.Fatal("independent orders were merged")
		}
	})
}

// Case 05. Keep the original event metadata in place while independently
// expiring one envelope. Both a new receipt and replay of a stored success
// must require the exact retained chain, not just a still-valid handoff.
func TestBusinessReceiptEvidenceGaps(t *testing.T) {
	for _, template := range []string{"purchase-review", "artifact-search"} {
		for _, lost := range []string{"web", "join", "preview", "withdraw", "receipt"} {
			for _, retry := range []bool{false, true} {
				if lost == "receipt" && !retry {
					continue
				}
				t.Run(fmt.Sprintf("%s/%s/replay=%t", template, lost, retry), func(t *testing.T) {
					runEnterpriseWorkflow(t, template, func(t *testing.T, _, _ string, e *Engine, obs model.Observation, _ job.Object) {
						ctx := t.Context()
						db := e.Store
						var web, join, preview string
						if err := db.DB.QueryRowContext(ctx, "SELECT origin_event,redeemed_event FROM workflow_handoffs WHERE destination='ssh'").Scan(&web, &join); err != nil {
							t.Fatal(err)
						}
						if err := db.DB.QueryRowContext(ctx, "SELECT origin_event FROM workflow_handoffs WHERE destination='mcp'").Scan(&preview); err != nil {
							t.Fatal(err)
						}
						prior, err := db.WorkflowInvestigation(ctx, web, 1, 0)
						if err != nil || len(prior) != 2 || prior[1].Status != "confirmed" || prior[1].DestinationEvent != join {
							t.Fatal("missing initial investigation", err)
						}
						if retry {
							r, err := e.Interact(ctx, obs, "synthetic")
							if err != nil || r.Status != 200 {
								t.Fatal("expected initial receipt", err, r.Status)
							}
						}
						if lost == "withdraw" {
							if err := db.WithdrawWorkflowEvidence(ctx, web, 1, e.clock()); err != nil {
								t.Fatal(err)
							}
						} else {
							id := map[string]string{"web": web, "join": join, "preview": preview, "receipt": obs.EventID.String()}[lost]
							if err := db.Write(ctx, func(tx *sql.Tx) error {
								r, err := tx.ExecContext(ctx, "DELETE FROM event_evidence WHERE event_id=?", id)
								if err != nil {
									return err
								}
								n, err := r.RowsAffected()
								if err != nil || n != 1 {
									return fmt.Errorf("expected one envelope, removed %d", n)
								}
								return nil
							}); err != nil {
								t.Fatal(err)
							}
						}
						got, _, replayed, err := e.InteractDelivery(ctx, obs, "synthetic", false)
						var body struct {
							Receipt string
							Object  *job.Object
						}
						want := 409
						if retry {
							want = 404
						}
						if err != nil || got.Status != want || replayed != retry || json.Unmarshal([]byte(got.Body), &body) != nil || body.Receipt != "" || body.Object != nil {
							t.Fatalf("missing evidence: got status=%d replay=%t err=%v, expected %d", got.Status, replayed, err, want)
						}
						if err := db.RefreshWorkflowInvestigations(ctx, e.clock()); err != nil {
							t.Fatal(err)
						}
						old, err := db.WorkflowInvestigation(ctx, web, 1, prior[1].Watermark)
						if err != nil || len(old) != 2 || old[1] != prior[1] {
							t.Fatal("historic confirmation changed", err)
						}
						if lost == "withdraw" || lost == "web" || lost == "join" {
							current, err := db.WorkflowInvestigation(ctx, web, 1, 0)
							if err != nil || len(current) != 3 || current[2].Status != "review" {
								t.Fatal("missing review state", err)
							}
						}
						var count int
						if err := db.DB.QueryRowContext(ctx, "SELECT count(*) FROM workflow_handoffs WHERE destination='mcp' AND redeemed_event<>''").Scan(&count); err != nil || (!retry && count != 0) || (retry && count != 1) {
							t.Fatal("wrong number of completed handoffs", count, err)
						}
					})
				})
			}
		}
	}
}
