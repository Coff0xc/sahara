package engine

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/store"
)

// Case 03. Start a private investigation copy before the first business
// event. Import the real synthetic workflow's two endpoints out of order.
// Only the source runs the workflow and issues a business receipt.
func TestBusinessArtifactDelayedEvidence(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "investigation.db")
	snapshot := func(s *store.Store) {
		if err := s.Backup(ctx, path); err != nil {
			t.Fatal(err)
		}
	}
	runPreparedWorkflow(t, "artifact-search", snapshot, func(t *testing.T, _, _ string, e *Engine, obs model.Observation, initial job.Object) {
		reply, err := e.Interact(ctx, obs, "synthetic")
		if err != nil || reply.Status != 200 || initial.Business.Record.Location != "releases/42/manifest.json" {
			t.Fatal("missing artifact review", err)
		}
		var h store.Handoff
		var dst string
		err = e.Store.DB.QueryRowContext(ctx, `SELECT proof,node_id,destination,policy_scope,origin_event,expires_at,from_http,redeemed_event
 FROM workflow_handoffs WHERE destination='mcp'`).Scan(&h.Proof, &h.NodeID, &h.Destination, &h.Scope, &h.Origin, &h.Expires, &h.FromHTTP, &dst)
		if err != nil || dst != obs.EventID.String() || !h.FromHTTP {
			t.Fatal("wrong handoff", err)
		}
		mirror, err := store.Open(ctx, path, strings.Repeat("k", 48))
		if err != nil {
			t.Fatal(err)
		}
		defer mirror.Close()
		importEvent := func(id, target string) {
			t.Helper()
			var event store.Event
			var session store.Session
			var sealed, sourceRef, fingerprint, signals string
			err := e.Store.Read(ctx, func(tx *sql.Tx) error {
				row := tx.QueryRowContext(ctx, `SELECT e.id,e.session_id,e.seq,e.created,e.target,e.method,e.signals,e.state,e.score,a.sealed,a.source_ref
 FROM events e JOIN event_evidence a ON e.id=a.event_id WHERE e.id=? AND a.node_id=? AND a.sealed<>''`, id, h.NodeID)
				if err := row.Scan(&event.ID, &event.SessionID, &event.Seq, &event.Created, &event.Target, &event.Method,
					&signals, &event.State, &event.Score, &sealed, &sourceRef); err != nil {
					return err
				}
				if err := json.Unmarshal([]byte(signals), &event.Signals); err != nil {
					return err
				}
				saved, ok, err := e.Store.ExistingEvent(ctx, tx, id)
				if err != nil || !ok || event.Target != target {
					return errors.New("missing original event")
				}
				fingerprint, event.Response = saved.Fingerprint, saved.Response
				session, ok, err = e.Store.SessionTx(ctx, tx, saved.SensorID, saved.SessionKey)
				if err != nil || !ok || session.ID != event.SessionID {
					return errors.New("missing event session")
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := mirror.Write(ctx, func(tx *sql.Tx) error {
				if err := mirror.SaveSession(ctx, tx, session); err != nil {
					return err
				}
				return mirror.InsertEvent(ctx, tx, event, fingerprint, h.NodeID, sealed, sourceRef)
			}); err != nil {
				t.Fatal(err)
			}
		}
		now := e.clock()
		importEvent(dst, job.Receipt)
		if err := mirror.RecordWorkflowReceipt(ctx, h.Origin, dst, h.NodeID, 1, now); err != nil {
			t.Fatal(err)
		}
		first, err := mirror.WorkflowInvestigation(ctx, h.Origin, 1, 0)
		if err != nil || len(first) != 1 || first[0].Status != "missing" || first[0].Reason != "origin_missing" || first[0].DestinationEvent != dst {
			t.Fatal("late upstream event was assumed present", err)
		}
		importEvent(h.Origin, job.Preview)
		if err := mirror.Write(ctx, func(tx *sql.Tx) error {
			at := model.Epoch(now.Add(time.Second))
			if err := mirror.InsertHandoffTx(ctx, tx, h, at); err != nil {
				return err
			}
			ok, _, err := store.RedeemHandoff(ctx, tx, h.Proof, h.NodeID, h.Destination, h.Scope, dst, at)
			if err != nil || !ok {
				return errors.New("missing local match")
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := mirror.RefreshWorkflowInvestigations(ctx, now.Add(2*time.Second)); err != nil {
				t.Fatal(err)
			}
		}
		current, err := mirror.WorkflowInvestigation(ctx, h.Origin, 1, 0)
		if err != nil || len(current) != 2 || current[0] != first[0] || current[1].Status != "confirmed" ||
			current[1].Reason != "evidence_supplemented" || current[1].DestinationEvent != dst || current[1].Watermark <= first[0].Watermark {
			t.Fatal("expected one correction after supplement", err)
		}
		old, err := mirror.WorkflowInvestigation(ctx, h.Origin, 1, first[0].Watermark)
		if err != nil || len(old) != 1 || old[0] != first[0] {
			t.Fatal("original watermark changed", err)
		}
		t.Log("edition 42 receipt first, preview second, missing -> confirmed, old watermark still missing")
	})
}
