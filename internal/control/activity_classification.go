package control

import (
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/enterprise"
)

const activityClassificationRoute = "POST /api/v1/enterprise/activity-classification"

func (s *Server) activityClassification(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		api.Error(w, 422, "invalid_classification_query")
		return
	}
	grant, ok := r.Context().Value(policyContextKey{}).(policyContext)
	if !ok || grant.permission != (enterprise.Permission{Action: "investigate", Class: "observations"}) {
		s.rejectSiteGrant(w, r)
		return
	}
	var input *enterprise.ActivityClassificationQuery
	if !api.DecodeJSON(w, r, &input, 4096) {
		return
	}
	now := time.Now().UTC()
	if input == nil || !input.Valid(now) {
		api.Error(w, 422, "invalid_classification_query")
		return
	}
	s.flow.reading.Add(1)
	defer s.flow.reading.Add(-1)
	ctx := r.Context()
	report, err := s.Store.ClassifyLocalActivities(ctx, grant.home, *input, now)
	if errors.Is(err, enterprise.ErrScope) {
		s.rejectSiteGrant(w, r)
		return
	}
	if err != nil {
		s.storageError(w, err)
		return
	}
	if err = s.Store.Write(ctx, func(tx *sql.Tx) error {
		return s.Store.Audit(ctx, tx, "enterprise_activity_classification_read", map[string]any{
			"requested": report.Requested, "recorded": report.Recorded, "source_status": report.SourceStatus,
			"mapping_version": report.Version,
		})
	}); err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, 200, report)
}
