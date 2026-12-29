package engine

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

// Both frozen inventories withdraw at 09:04. Exercise the persisted business
// responses at the last instant before refresh and the first instant after it.
func TestBusinessSnapshotBoundaries(t *testing.T) {
	for _, template := range []string{"purchase-review", "artifact-search"} {
		t.Run(template, func(t *testing.T) {
			runEnterpriseWorkflow(t, template, func(t *testing.T, _, path string, e *Engine, ref model.Observation, initial job.Object) {
				ctx := t.Context()
				start := e.clock()
				// Commit just before withdrawal and discard the response at the
				// transport boundary. Reopen before the client can retry it.
				original := *e
				original.clock = func() time.Time { return start.Add(239 * time.Second) }
				held, _, duplicate, err := original.InteractDelivery(ctx, ref, "synthetic", false)
				if err != nil || duplicate || held.Status != 200 {
					t.Fatal("initial commit failed", err, held.Status)
				}
				if err := e.Store.Close(); err != nil {
					t.Fatal(err)
				}
				e.Store, err = store.Open(ctx, path, strings.Repeat("k", 48))
				if err != nil {
					t.Fatal(err)
				}
				var liveDigest, renewedDigest string
				for i, sec := range []int{240, 359, 360, 3600} {
					when := start.Add(time.Duration(sec) * time.Second)
					for j, protocol := range []string{"http", "ssh"} {
						w := *e
						w.clock = func() time.Time { return when }
						method := model.Method("GET")
						if protocol == "ssh" {
							method = "SSH"
						}
						obs := model.Observation{EventID: uuid.New(), SessionKey: strings.Repeat(fmt.Sprintf("%x", i*2+j+4), 64), PeerRef: ref.PeerRef, SensorID: "pilot-" + protocol, Transport: protocol, Method: method, Target: job.Open, Respond: true, WorkflowBundle: ref.WorkflowBundle}
						reply, err := w.Interact(ctx, obs, "synthetic")
						o, ok := job.ReadObject(reply.Body)
						if err != nil || reply.Status != 200 || !ok || o.Business == nil || o.Business.Record == nil || o.ID != initial.ID || o.Business.Edition != 42 {
							t.Fatal("missing order or manifest", sec, protocol, reply.Status, err)
						}
						v := o.Business
						old := protocol == "ssh" && sec < 360
						status, revision, units, amount := "withdrawn", 2, 0, 0
						if old {
							status, revision, units, amount = "approved", 1, 48, 3120
						} else if sec == 3600 {
							status, revision, units, amount = "reapproved", 3, 48, 3120
						}
						if !v.ObservedAt.Equal(when) || v.Status != status || o.Revision != revision || v.CanPreview() != (revision != 2) {
							t.Fatal("wrong visible version", sec, protocol, v.Status, o.Revision)
						}
						expected := when
						if old {
							expected = start
						}
						if !v.SnapshotAt.Equal(expected) {
							t.Fatal("wrong snapshot boundary", protocol, sec, v.SnapshotAt, expected)
						}
						if liveDigest == "" {
							liveDigest = v.ContentSHA256
						}
						want := liveDigest
						if old {
							want = initial.Business.ContentSHA256
						} else if revision == 3 {
							if renewedDigest == "" {
								renewedDigest = v.ContentSHA256
							}
							want = renewedDigest
							if want == liveDigest || want == initial.Business.ContentSHA256 {
								t.Fatal("reapproval reused a prior version")
							}
						}
						if want == "" || liveDigest == initial.Business.ContentSHA256 || v.ContentSHA256 != want {
							t.Fatal("inconsistent projected content")
						}
						if template == "purchase-review" {
							p := v.Record.Purchase
							if p == nil || p.Number != "PO-000042" || p.Amount != 3120 || p.Reserved != amount || p.Allocated != units || p.Budget-p.Reserved != 5000-amount {
								t.Fatal("reservation mismatch")
							}
						} else if v.Record.Location != "releases/42/manifest.json" {
							t.Fatal("wrong manifest")
						}
						var raw string
						if err := e.Store.DB.QueryRowContext(ctx, "SELECT response FROM events WHERE id=?", obs.EventID.String()).Scan(&raw); err != nil || raw == "" {
							t.Fatal("read not recorded", err)
						}
						if protocol == "http" && sec == 240 {
							// The live r2 view must never be spliced into a delayed r1 receipt.
							got, _, replay, err := w.InteractDelivery(ctx, ref, "synthetic", false)
							prior, ok := job.ReadObject(got.Body)
							if err != nil || !replay || got != held || !ok || prior.Business == nil || prior.Revision != 1 ||
								prior.Business.ContentSHA256 != initial.Business.ContentSHA256 || prior.Business.ContentSHA256 == liveDigest {
								t.Fatal("lost or mixed revision on delayed reply", got.Status, err)
							}
						}
					}
				}
				var receipts int
				if err := e.Store.DB.QueryRowContext(ctx, "SELECT count(*) FROM events WHERE target=?", job.Receipt).Scan(&receipts); err != nil || receipts != 1 {
					t.Fatal("post-commit interruption duplicated receipt", receipts, err)
				}
				t.Log("09:03:59 r1 reply lost, 09:04 current r2 and retry r1, 09:06 converged, 10:00 r3, one receipt")
			})
		})
	}
}
