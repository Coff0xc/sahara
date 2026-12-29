package control

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"reflect"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/store"
)

// Re-read the release under the publish transaction. A revision transition
// between the heartbeat and approval must wait for the next sensor check.
func checkPurchaseCanary(d store.WorkflowDeployment, report swarmObservation) error {
	e := d.Definition.Enterprise
	now := time.Now().UTC()
	if !d.Loaded || d.Bundle != report.Purchase || e == nil || e.Input.Purchase == nil || !now.Before(e.Input.PlacementUntil) {
		return errSwarmConflict
	}
	current, revision := e.ProjectAt("http", now)
	if current.Record == nil || current.Record.Purchase == nil || revision != report.PurchaseRevision || current.ContentSHA256 != report.PurchaseDigest {
		return errSwarmConflict
	}
	return nil
}

// Keep the modelled order distinct from retained handoff evidence. A row is
// counted as a receipt only if the actual response matches its historical
// projection and the originating handoff is still present.
type purchaseRead struct {
	Event    string    `json:"event_id"`
	Protocol string    `json:"protocol"`
	Revision int       `json:"revision"`
	Number   string    `json:"number"`
	Observed time.Time `json:"observed_at"`
	Snapshot time.Time `json:"snapshot_at"`
	Result   string    `json:"result"`
}

func reviewPurchaseRead(d store.WorkflowDeployment, id, protocol string, reply model.Reply, receipt, linked bool) (purchaseRead, bool) {
	obj, ok := job.ReadObject(reply.Body)
	if !ok || reply.Status != 200 || obj.Scenario != d.Version || obj.Generation != d.Generation || obj.Business == nil || obj.Business.Record == nil || obj.Business.Record.Purchase == nil {
		return purchaseRead{}, false
	}
	if receipt {
		protocol = "mcp"
	}
	b := obj.Business
	observed := purchaseRead{id, protocol, obj.Revision, b.Record.Purchase.Number, b.ObservedAt, b.SnapshotAt, "matches"}
	e := d.Definition.Enterprise
	if e == nil {
		return purchaseRead{}, false
	}
	expected, rev := e.ProjectAt(protocol, b.ObservedAt)
	switch {
	case obj.ID != e.ObjectID || rev != obj.Revision || b.ContentSHA256 != expected.ContentSHA256 || b.SourceEvent != expected.SourceEvent || !b.SnapshotAt.Equal(expected.SnapshotAt) || !reflect.DeepEqual(b.Record, expected.Record):
		observed.Result = "diverged"
	case receipt && !linked:
		observed.Result = "missing_origin"
	case receipt:
		observed.Result = "receipt"
	case protocol == "ssh":
		_, live := e.ProjectAt("http", b.ObservedAt)
		if live != rev {
			observed.Result = "snapshot"
		}
	}
	return observed, true
}

func (s *Server) swarmPurchase(w http.ResponseWriter, r *http.Request) {
	node := r.URL.Query().Get("node")
	if !config.ValidNodeID(node) {
		api.Error(w, 422, "invalid_node")
		return
	}
	ctx := r.Context()
	var d store.WorkflowDeployment
	var current *job.PurchaseOrder
	records := []purchaseRead{}
	receipts, diverged, scanned := 0, 0, 0
	err := s.Store.Read(ctx, func(tx *sql.Tx) error {
		var err error
		d, err = store.WorkflowDeploymentTx(ctx, tx, node)
		if err != nil {
			return err
		}
		e := d.Definition.Enterprise
		if !d.Loaded || e == nil || e.Input.Purchase == nil {
			return nil
		}
		now := time.Now().UTC()
		live, _ := e.ProjectAt("http", now)
		if now.Before(e.Input.PlacementUntil) && live.Record != nil {
			current = live.Record.Purchase
		}
		rows, err := tx.QueryContext(ctx, `SELECT e.id,s.transport,e.response,e.target,EXISTS(
 SELECT 1 FROM workflow_handoffs h JOIN events o ON o.id=h.origin_event
 WHERE h.node_id=?1 AND h.redeemed_event=e.id AND h.destination='mcp')
 FROM events e JOIN sessions s ON s.id=e.session_id
 WHERE s.sensor_id IN (?1||'-http',?1||'-ssh')
 AND e.target IN (?2,?3,?4,?5) ORDER BY e.created DESC,e.id DESC LIMIT 200`, node, job.Open, job.List, job.Preview, job.Receipt)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, protocol, raw, target string
			var linked bool
			if err := rows.Scan(&id, &protocol, &raw, &target, &linked); err != nil {
				return err
			}
			scanned++
			var reply model.Reply
			if err := json.Unmarshal([]byte(raw), &reply); err != nil {
				return err
			}
			read, ok := reviewPurchaseRead(d, id, protocol, reply, target == job.Receipt, linked)
			if !ok {
				continue
			}
			records = append(records, read)
			switch read.Result {
			case "receipt":
				receipts++
			case "diverged":
				diverged++
			}
		}
		return rows.Err()
	})
	if err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, 200, map[string]any{"node": node, "version": d.Version, "generation": d.Generation, "current": current, "records": records, "receipts": receipts, "diverged": diverged, "scanned": scanned})
}
