package terminal

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/workflow"
)

// Expectations are fixed independently of the projections. In the approved
// first-day inventory, the 09:04 withdrawal ends at 09:49 (local time).
func TestBusinessReviewLoopback(t *testing.T) {
	for _, line := range []struct {
		template, kind, receipt string
		count                   int
	}{{"purchase-review", "purchase_order", "purchase_review", 5}, {"artifact-search", "artifact", "artifact_review", 3}} {
		t.Run(line.template, func(t *testing.T) {
			runBusinessLine(t, line.template, func(site reviewStation, services []string) {
				if len(services) != line.count {
					t.Fatal("incomplete plan")
				}
				paths := map[string]string{
					"erp": "/erp/api/purchase-orders", "finance": "/finance/v1/ledger", "oa": "/oa/api/requests", "wms": "/wms/v1/inventory",
					"supply-receipts": "/supply/v1/receipts", "git": "/api/v4/projects", "ci": "/ci/api/json", "registry": "/v2/_catalog",
				}
				c := deviceHTTP(t, site.ep, false)
				defer c.CloseIdleConnections()
				order := func(p *job.PurchaseOrder) {
					t.Helper()
					if p == nil || p.Number != "PO-000042" || p.Units != 48 || p.Budget != 5000 || p.Amount != 3120 || p.Reserved != 3120 || p.Allocated != 48 || p.Revision != 3 || p.Approval != "reapproved" || p.Review != "ready" {
						t.Fatal("purchase does not balance", p)
					}
				}
				for _, id := range services {
					t.Log("checking resource", id)
					raw, h := deviceRequest(t, site.ctx, c, site.ep.web()+paths[id], "GET", nil, nil, 200)
					var body struct {
						Resource, Build, Status, Project, Result, Manifest, Step string
						Edition, Revision                                        int
						Purchase                                                 *job.PurchaseOrder
						Data                                                     json.RawMessage `json:"manifest_data"`
						Digest                                                   string          `json:"manifest_sha256"`
						Snapshot                                                 json.RawMessage
					}
					if err := json.Unmarshal(raw, &body); err != nil || body.Resource != id || body.Edition != 42 || body.Revision != 3 || body.Snapshot != nil || h.Get("Cache-Control") != "no-store" {
						t.Fatal("unexpected resource", id, err, body.Edition, body.Revision)
					}
					if line.template == "purchase-review" {
						order(body.Purchase)
						if body.Step != "visible" {
							t.Fatal("workflow step unavailable", id, body.Step)
						}
					} else {
						const manifest = `{"build":"build-000042","edition":42,"revision":3}`
						if body.Status != "reapproved" || body.Build != "build-000042" || id == "git" && body.Project != "releases" || id == "ci" && body.Result != "ready" ||
							id == "registry" && (body.Manifest != "releases/42/manifest.json" || string(body.Data) != manifest || body.Digest != fmt.Sprintf("%x", sha256.Sum256([]byte(manifest)))) ||
							id != "registry" && (body.Data != nil || body.Digest != "" || body.Manifest != "") {
							t.Fatal("artifact inconsistency", id)
						}
					}
				}
				httpView, sshView, mcpView := reviewClients(t, site.ctx, site.ep, line.kind, line.receipt)
				b := httpView.Object.Business
				for _, r := range []deviceReply{httpView, sshView, mcpView} {
					v := r.Object.Business
					if r.Object.ID == "" || r.Object.ID != httpView.Object.ID || r.Object.Generation != httpView.Object.Generation || r.Object.Revision != 3 ||
						v.Record == nil || v.Status != "reapproved" || v.Edition != 42 || v.SourceEvent == "" || v.SourceEvent != b.SourceEvent || v.ContentSHA256 == "" ||
						v.ContentSHA256 != b.ContentSHA256 || v.InventorySHA256 == "" || v.InventorySHA256 != b.InventorySHA256 || v.InventoryRevision != 1 ||
						v.Record.Permission != "preview_only" || v.SnapshotAt.After(v.ObservedAt) || v.ObservedAt.Sub(v.SnapshotAt).Seconds() >= 360 {
						t.Fatal("protocol or revision mismatch", r.Object.Kind, r.Object.Revision, v.Status, v.Edition)
					}
					if line.template == "purchase-review" {
						order(v.Record.Purchase)
					} else if v.Record.Location != "releases/42/manifest.json" {
						t.Fatal("wrong release location")
					}
				}
				site.sync(t)
				var history store.SwarmReadPage
				raw := site.management(t, "GET", "/api/v1/swarm?view=read-history&node="+deviceNode, nil, 200)
				if err := json.Unmarshal(raw, &history); err != nil || history.Total != int64(line.count) || history.Missing != 0 || len(history.Items) != line.count {
					t.Fatal("unreconciled resource outcomes", err, history.Total)
				}
				for _, item := range history.Items {
					if paths[item.Service] == "" || item.Revision != 2 || item.Generation != 1 || item.State != "write_succeeded" || item.Reason != "receipt_unknown" {
						t.Fatal("unexpected delivery result for", item.Service)
					}
					delete(paths, item.Service)
				}
				var edges []workflow.Edge
				err := site.center.Store.Read(site.ctx, func(tx *sql.Tx) error {
					var receipts int
					var session string
					if err := tx.QueryRowContext(site.ctx, "SELECT count(*),coalesce(min(session_id),'') FROM events WHERE target=?", job.Receipt).Scan(&receipts, &session); err != nil {
						return err
					}
					if receipts != 1 {
						return fmt.Errorf("expected one MCP receipt, got %d", receipts)
					}
					tasks, err := store.WorkflowTasksTx(site.ctx, tx, session)
					if err != nil {
						return err
					}
					if len(tasks) != 1 || len(tasks[0].Sessions) != 3 || len(tasks[0].Edges) != 2 || len(tasks[0].Gaps) != 0 || tasks[0].Stages[workflow.Receipt] != "observed" {
						return fmt.Errorf("missing verified task chain")
					}
					edges = tasks[0].Edges
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
				for _, edge := range edges {
					if edge.Association != "verified_reference" {
						t.Fatal("unconfirmed edge")
					}
					var page struct {
						Items []store.WorkflowInvestigationRevision
					}
					raw = site.management(t, "GET", "/api/v1/swarm?view=investigations&origin="+edge.OriginEvent+"&generation=1", nil, 200)
					if json.Unmarshal(raw, &page) != nil || len(page.Items) != 2 || page.Items[0].Status != "missing" || page.Items[1].Status != "confirmed" ||
						page.Items[1].DestinationEvent != edge.DestinationEvent || page.Items[0].Watermark >= page.Items[1].Watermark {
						t.Fatal("unreconciled investigation")
					}
				}
				t.Logf("dynamic=%d/%d edition=42 revision=3 channels=3 edges=2 receipts=1 write_receipt_unknown=%d", line.count, line.count, line.count)
			})
		})
	}
}
