package control

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/swarm"
)

func (s *Server) recordSwarmReads(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id, ok := identityFrom(r.Context())
	if !ok {
		api.Error(w, 403, "registered_node_required")
		return
	}
	var batch swarm.ReadBatch
	if !api.DecodeJSON(w, r, &batch, 16<<10) {
		return
	}
	if !batch.Valid() {
		api.Error(w, 422, "invalid_swarm_reads")
		return
	}
	if !id.Owns(batch.SensorID, "http") {
		api.Error(w, 403, "node_identity_mismatch")
		return
	}
	if batch.Generation != id.Version {
		api.Error(w, 409, "swarm_generation_mismatch")
		return
	}
	added, err := s.Store.StoreSwarmReads(r.Context(), s.Config.EnterpriseSite, id.ID, id.EvidenceKey, batch)
	switch {
	case errors.Is(err, enterprise.ErrScope):
		api.Error(w, 403, "swarm_read_scope_denied")
	case errors.Is(err, store.ErrSwarmReadMissing):
		api.Error(w, 409, "swarm_observation_missing")
	case errors.Is(err, store.ErrSwarmReadConflict):
		api.Error(w, 409, "swarm_result_conflict")
	case errors.Is(err, store.ErrSwarmReadGeneration):
		api.Error(w, 409, "swarm_generation_mismatch")
	case errors.Is(err, store.ErrSwarmReadForbidden):
		api.Error(w, 403, "node_identity_mismatch")
	case errors.Is(err, store.ErrSwarmReadInvalid):
		api.Error(w, 422, "invalid_swarm_reads")
	case err != nil:
		s.storageError(w, err)
	default:
		api.JSON(w, 200, batch.Acknowledgement(added))
	}
}

// This view is scoped to one node in the local control store. It never
// returns evidence, peer data, response content or underlying writer errors.
func (s *Server) swarmReadHistory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.Config.EnterprisePolicyFile != "" {
		api.Error(w, 403, "swarm_read_scope_denied")
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(r.URL.RawQuery) > 512 {
		api.Error(w, 422, "invalid_swarm_read_query")
		return
	}
	for key, values := range q {
		if len(values) != 1 || key != "view" && key != "node" && key != "before" && key != "limit" {
			api.Error(w, 422, "invalid_swarm_read_query")
			return
		}
	}
	node := q.Get("node")
	limit, err := queryInt(q.Get("limit"), 50, 1, 100)
	if err != nil || !config.ValidNodeID(node) {
		api.Error(w, 422, "invalid_swarm_read_query")
		return
	}
	var before int64
	if q.Has("before") {
		before, err = strconv.ParseInt(q.Get("before"), 10, 64)
		if err != nil || before <= 0 {
			api.Error(w, 422, "invalid_swarm_read_query")
			return
		}
	}
	page, err := s.Store.SwarmReadHistory(r.Context(), s.Config.EnterpriseSite, node, before, limit)
	if errors.Is(err, enterprise.ErrScope) {
		api.Error(w, 403, "swarm_read_scope_denied")
		return
	}
	if errors.Is(err, store.ErrSwarmReadMissing) {
		api.Error(w, 404, "node_not_found")
		return
	}
	if err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, 200, page)
}
