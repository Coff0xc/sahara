package control

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/workflow"
)

const workflowReplayRoute = "POST /api/v1/sessions/{session_id}/workflow-replay"

// Detect late arrivals, retention and revocations between opening the
// timeline and running an experiment. This digest never authorizes a read.
func workflowSnapshot(tasks any) string {
	h := sha256.New()
	if err := json.NewEncoder(h).Encode(tasks); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (s *Server) workflowReplay(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id, ok := pathUUID(w, r)
	if !ok {
		return
	}
	var in struct {
		Snapshot string   `json:"snapshot"`
		Task     int      `json:"task"`
		Through  *float64 `json:"through"`
		Exclude  []string `json:"exclude"`
		Claim    string   `json:"claim"`
	}
	if !api.DecodeJSON(w, r, &in, 128<<10) {
		return
	}
	if len(in.Snapshot) != 2*sha256.Size || in.Through == nil || in.Task < 0 || len(in.Exclude) > 2048 {
		api.Error(w, 422, "validation_failed")
		return
	}
	var tasks []workflow.Task
	err := s.Store.Read(r.Context(), func(tx *sql.Tx) error {
		var err error
		tasks, err = store.WorkflowTasksTx(r.Context(), tx, id)
		return err
	})
	if err != nil {
		s.storageError(w, err)
		return
	}
	if in.Snapshot != workflowSnapshot(tasks) {
		api.Error(w, 409, "workflow_snapshot_changed")
		return
	}
	if in.Task >= len(tasks) {
		api.Error(w, 422, "validation_failed")
		return
	}
	result, err := workflow.Replay(tasks[in.Task], *in.Through, in.Exclude, in.Claim)
	if err != nil {
		api.Error(w, 422, "validation_failed")
		return
	}
	api.JSON(w, http.StatusOK, result)
}
