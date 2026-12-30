package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/investigation"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/nodes"
	"github.com/Coff0xc/sahara/internal/store"
)

func (value *Server) overview(writer http.ResponseWriter, request *http.Request) {
	result, err := value.Store.Overview(request.Context())
	if err != nil {
		value.storageError(writer, err)
		return
	}
	runtime, err := value.runtimeStatus(request.Context())
	if err != nil {
		value.storageError(writer, err)
		return
	}
	tasks, err := value.Store.WorkflowSummary(request.Context())
	if err != nil {
		value.storageError(writer, err)
		return
	}
	result["workflow_summary"] = tasks
	now := time.Now()
	if result["watch"], err = value.watchList(request.Context(), now); err != nil {
		value.storageError(writer, err)
		return
	}
	if result["capacity_trend"], err = value.capacityHistory(request.Context(), now); err != nil {
		value.storageError(writer, err)
		return
	}
	result["runtime_status"] = runtime
	if result["review_ai"], err = value.reviewAISummary(request.Context()); err != nil {
		value.storageError(writer, err)
		return
	}
	result["build"] = map[string]any{"version": Version, "database_schema": store.SchemaVersion}
	result["require_evidence_approval"] = value.Config.RequireEvidenceApproval
	if value.ManagedLocal {
		result["managed_local"] = true
	}
	counters := value.Broker.Counters()
	result["model"] = map[string]any{
		"enabled": value.Config.LLMURL != "", "configured": value.Config.LLMURL != "", "daily_limit": value.Config.LLMDailyCalls,
		"successes": counters.Successes, "failures": counters.Failures, "skipped": counters.Skipped,
	}
	api.JSON(writer, http.StatusOK, result)
}

func (value *Server) sessions(writer http.ResponseWriter, request *http.Request) {
	query := request.URL.Query()
	sourceFilter := query.Get("source_filter")
	stage := query.Get("restore_stage")
	if !store.ValidSourceFilter(sourceFilter) || !store.ValidRestoreStage(stage) {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	classification := query.Get("classification")
	if classification != "" && classification != "unknown" && classification != "automation" && classification != "suspected_agent" {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	limit, err := queryInt(query.Get("limit"), 50, 1, 200)
	if err != nil {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	offset, err := queryInt(query.Get("offset"), 0, 0, 10000)
	if err != nil {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	nodeID := query.Get("node_id")
	if nodeID != "" && !validNodeID(nodeID) {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	f := store.SessionBrowse{Classification: classification, Limit: limit + 1, Offset: offset, NodeID: nodeID,
		Source: sourceFilter, Stage: stage, Query: strings.TrimSpace(query.Get("q"))}
	if len(f.Query) > 100 || strings.ContainsRune(f.Query, 0) || len(query["cursor"]) > 1 || len(query["q"]) > 1 {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	if cursor := query.Get("cursor"); cursor != "" {
		stamp, id, ok := strings.Cut(cursor, ",")
		before, err := strconv.ParseFloat(stamp, 64)
		if !ok || offset != 0 || err != nil || math.IsNaN(before) || math.IsInf(before, 0) || before < 0 || len(id) != 36 || !validUUID(id) {
			api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
			return
		}
		f.Before, f.AfterID = before, id
	}
	items, err := value.Store.BrowseSessions(request.Context(), f)
	if err != nil {
		value.storageError(writer, err)
		return
	}
	next := ""
	if len(items) > limit {
		items = items[:limit]
		last := items[limit-1]
		next = strconv.FormatFloat(last["last_seen"].(float64), 'g', -1, 64) + "," + last["id"].(string)
	}
	if _, err = value.learningResults(request.Context(), items); err != nil {
		value.storageError(writer, err)
		return
	}
	for _, item := range items {
		if hits, ok := item["learned"].([]map[string]any); ok {
			item["learned_count"] = len(hits)
			delete(item, "learned")
		}
	}
	api.JSON(writer, http.StatusOK, map[string]any{"items": items, "offset": offset, "limit": limit, "next_cursor": next})
}

func (value *Server) session(writer http.ResponseWriter, request *http.Request) {
	sessionID := request.PathValue("session_id")
	if !validUUID(sessionID) {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	after, err := queryInt(request.URL.Query().Get("after"), 0, 0, 1<<30)
	if err != nil {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	limit, err := queryInt(request.URL.Query().Get("limit"), 200, 1, 200)
	if err != nil {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	result, found, err := value.Store.SessionPage(request.Context(), sessionID, after, limit)
	if err != nil {
		value.storageError(writer, err)
		return
	}
	if !found {
		api.Error(writer, http.StatusNotFound, "session_not_found")
		return
	}
	if _, err = value.learningResults(request.Context(), []map[string]any{result}); err != nil {
		value.storageError(writer, err)
		return
	}
	api.JSON(writer, http.StatusOK, result)
}

func (value *Server) analysis(writer http.ResponseWriter, request *http.Request) {
	sessionID, ok := pathUUID(writer, request)
	if !ok {
		return
	}
	result, err := value.Investigation.Analysis(request.Context(), sessionID)
	if err != nil {
		value.investigationError(writer, err)
		return
	}
	result["workflow_snapshot"] = workflowSnapshot(result["workflow_tasks"])
	api.JSON(writer, http.StatusOK, result)
}

func (value *Server) evidence(writer http.ResponseWriter, request *http.Request) {
	sessionID, ok := pathUUID(writer, request)
	if !ok {
		return
	}
	after, err := queryInt(request.URL.Query().Get("after"), 0, 0, 1<<30)
	if err != nil {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	q := request.URL.Query()
	through, err := investigation.ParseThrough(q.Get("through"))
	if err != nil || len(q["through"]) > 1 || len(q["after"]) > 1 || through != nil && (*through < after || *through > 1<<30) {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	result, err := value.Investigation.EvidencePage(request.Context(), sessionID, after, through)
	if err != nil {
		value.investigationError(writer, err)
		return
	}
	api.JSON(writer, http.StatusOK, result)
}

func (value *Server) report(writer http.ResponseWriter, request *http.Request) {
	sessionID, ok := pathUUID(writer, request)
	if !ok {
		return
	}
	after, err := queryInt(request.URL.Query().Get("after"), 0, 0, 1<<30)
	if err != nil {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	through, err := investigation.ParseThrough(request.URL.Query().Get("through"))
	if err != nil {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	result, err := value.Investigation.Report(request.Context(), sessionID, after, through)
	if err != nil {
		value.investigationError(writer, err)
		return
	}
	writer.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"investigation-%s.json\"", sessionID))
	api.JSON(writer, http.StatusOK, result)
}

func (value *Server) contain(writer http.ResponseWriter, request *http.Request) {
	sessionID, ok := pathUUID(writer, request)
	if !ok {
		return
	}
	var change investigation.ContainmentChange
	if !api.DecodeJSON(writer, request, &change, api.MaxDocumentBody) {
		return
	}
	result, err := value.Investigation.Contain(request.Context(), sessionID, change)
	if err != nil {
		value.investigationError(writer, err)
		return
	}
	api.JSON(writer, http.StatusOK, result)
}

func (value *Server) release(writer http.ResponseWriter, request *http.Request) {
	sessionID, ok := pathUUID(writer, request)
	if !ok {
		return
	}
	if err := value.Investigation.Release(request.Context(), sessionID); err != nil {
		value.investigationError(writer, err)
		return
	}
	api.JSON(writer, http.StatusOK, map[string]string{"status": "released"})
}

func (value *Server) alerts(writer http.ResponseWriter, request *http.Request) {
	query := request.URL.Query()
	sourceFilter := query.Get("source_filter")
	if !store.ValidSourceFilter(sourceFilter) {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	status := query.Get("status")
	if status != "" && status != "open" && status != "acknowledged" && status != "closed" {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	limit, err := queryInt(query.Get("limit"), 50, 1, 200)
	if err != nil {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	offset, err := queryInt(query.Get("offset"), 0, 0, 10000)
	if err != nil {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	if query.Has("view") {
		// Manual corroboration is a separate, read-only case projection.
		// Never turn a withdrawn association into a persistent alert.
		session := query.Get("session_id")
		if query.Get("view") != "corroborated" || len(query["view"]) != 1 || len(query["session_id"]) > 1 ||
			session != "" && !validUUID(session) || status != "" || sourceFilter != "all" {
			api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
			return
		}
		items, err := value.Store.CorroboratedSequences(request.Context(), session, limit+1, offset)
		if err != nil {
			value.storageError(writer, err)
			return
		}
		api.JSON(writer, http.StatusOK, map[string]any{"items": items[:min(limit, len(items))], "more": len(items) > limit, "offset": offset})
		return
	}
	items, err := value.Store.AlertsWithSourceFilter(request.Context(), status, limit+1, offset, sourceFilter)
	if err != nil {
		value.storageError(writer, err)
		return
	}
	api.JSON(writer, http.StatusOK, map[string]any{"items": items[:min(limit, len(items))], "offset": offset, "limit": limit, "more": len(items) > limit && offset+limit <= 10000})
}

func (value *Server) alert(writer http.ResponseWriter, request *http.Request) {
	alertID := request.PathValue("alert_id")
	if !validUUID(alertID) {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	var change investigation.AlertChange
	if !api.DecodeJSON(writer, request, &change, api.MaxDocumentBody) {
		return
	}
	result, err := value.Investigation.ChangeAlert(request.Context(), alertID, change)
	if err != nil {
		value.investigationError(writer, err)
		return
	}
	api.JSON(writer, http.StatusOK, result)
}

func (value *Server) policy(writer http.ResponseWriter, request *http.Request) {
	result, err := value.Store.Policy(request.Context(), "")
	if err != nil {
		value.storageError(writer, err)
		return
	}
	api.JSON(writer, http.StatusOK, result)
}

func (value *Server) changePolicy(writer http.ResponseWriter, request *http.Request) {
	value.changePolicyFor(writer, request, "")
}

func (value *Server) changeNodePolicy(writer http.ResponseWriter, request *http.Request) {
	nodeID := request.PathValue("node_id")
	if !validNodeID(nodeID) {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	if err := value.Registry.Required(request.Context(), nodeID); err != nil {
		value.nodeError(writer, err)
		return
	}
	value.changePolicyFor(writer, request, nodeID)
}

func (value *Server) changePolicyFor(writer http.ResponseWriter, request *http.Request, nodeID string) {
	var change model.PolicyChange
	if !api.DecodeJSON(writer, request, &change, api.MaxDocumentBody) {
		return
	}
	if err := change.Validate(); err != nil {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	result, changed, err := value.Store.ChangePolicy(request.Context(), change, nodeID)
	if err != nil {
		value.storageError(writer, err)
		return
	}
	if !changed {
		api.Error(writer, http.StatusConflict, "policy_version_conflict")
		return
	}
	api.JSON(writer, http.StatusOK, result)
}

func (value *Server) nodePolicyAdmin(writer http.ResponseWriter, request *http.Request) {
	nodeID := request.PathValue("node_id")
	if !validNodeID(nodeID) {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	if err := value.Registry.Required(request.Context(), nodeID); err != nil {
		value.nodeError(writer, err)
		return
	}
	result, err := value.Store.Policy(request.Context(), nodeID)
	if err != nil {
		value.storageError(writer, err)
		return
	}
	api.JSON(writer, http.StatusOK, result)
}

func (value *Server) resetNodePolicy(writer http.ResponseWriter, request *http.Request) {
	nodeID := request.PathValue("node_id")
	if !validNodeID(nodeID) {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	expected, err := queryInt(request.URL.Query().Get("expected_version"), 0, 1, 1<<30)
	if err != nil {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	result, err := value.Registry.ResetPolicy(request.Context(), nodeID, expected)
	if err != nil {
		value.nodeError(writer, err)
		return
	}
	api.JSON(writer, http.StatusOK, result)
}

func (value *Server) listNodes(writer http.ResponseWriter, request *http.Request) {
	items, err := value.Registry.List(request.Context())
	if err != nil {
		value.storageError(writer, err)
		return
	}
	response := map[string]any{"items": items, "limit": value.Config.MaxNodes, "legacy_enabled": value.Config.AllowLegacy}
	if value.Config.EnterpriseSite != "" {
		response["enterprise_inventory"] = true
	}
	api.JSON(writer, http.StatusOK, response)
}

func (value *Server) createNode(writer http.ResponseWriter, request *http.Request) {
	var input nodes.CreateInput
	if !api.DecodeJSON(writer, request, &input, api.MaxDocumentBody) {
		return
	}
	result, err := value.Registry.Create(request.Context(), input)
	if err != nil {
		switch {
		case errors.Is(err, nodes.ErrConflict), errors.Is(err, nodes.ErrCapacity), errors.Is(err, nodes.ErrNotFound):
			value.nodeError(writer, err)
		default:
			api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		}
		return
	}
	api.JSON(writer, http.StatusCreated, result)
}

func (value *Server) rotateNode(writer http.ResponseWriter, request *http.Request) {
	nodeID := request.PathValue("node_id")
	if !validNodeID(nodeID) {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	if err := value.Registry.Required(request.Context(), nodeID); err != nil {
		value.nodeError(writer, err)
		return
	}
	var input nodes.VersionInput
	if !api.DecodeJSON(writer, request, &input, api.MaxDocumentBody) {
		return
	}
	if input.ExpectedVersion < 1 {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	result, err := value.Registry.Credential(request.Context(), nodeID, input.ExpectedVersion, true)
	if err != nil {
		value.nodeError(writer, err)
		return
	}
	api.JSON(writer, http.StatusOK, result)
}

func (value *Server) rotateNodeEvidenceKey(writer http.ResponseWriter, request *http.Request) {
	nodeID := request.PathValue("node_id")
	if !validNodeID(nodeID) {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	var input nodes.VersionInput
	if !api.DecodeJSON(writer, request, &input, api.MaxDocumentBody) {
		return
	}
	if input.ExpectedVersion < 1 {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	result, err := value.Registry.RotateEvidenceKey(request.Context(), nodeID, input.ExpectedVersion)
	if err != nil {
		value.nodeError(writer, err)
		return
	}
	api.JSON(writer, http.StatusOK, result)
}

func (value *Server) revokeNode(writer http.ResponseWriter, request *http.Request) {
	nodeID := request.PathValue("node_id")
	if !validNodeID(nodeID) {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	if err := value.Registry.Required(request.Context(), nodeID); err != nil {
		value.nodeError(writer, err)
		return
	}
	expected, err := queryInt(request.URL.Query().Get("expected_version"), 0, 1, 1<<30)
	if err != nil {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	result, err := value.Registry.Credential(request.Context(), nodeID, expected, false)
	if err != nil {
		value.nodeError(writer, err)
		return
	}
	api.JSON(writer, http.StatusOK, result)
}

func (value *Server) exportEvents(writer http.ResponseWriter, request *http.Request) {
	limit, err := queryInt(request.URL.Query().Get("limit"), 1000, 1, 10000)
	if err != nil {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	if err := value.Store.Write(request.Context(), func(tx *sql.Tx) error {
		return value.Store.Audit(request.Context(), tx, "events_exported", map[string]any{"limit": limit})
	}); err != nil {
		value.storageError(writer, err)
		return
	}
	rows, err := value.Store.ExportRows(request.Context(), limit)
	if err != nil {
		value.storageError(writer, err)
		return
	}
	writer.Header().Set("Content-Type", "application/x-ndjson")
	writer.Header().Set("Content-Disposition", "attachment; filename=\"sahara-events.jsonl\"")
	writer.WriteHeader(http.StatusOK)
	encoder := json.NewEncoder(writer)
	for _, row := range rows {
		if err := encoder.Encode(row); err != nil {
			return
		}
	}
}

func (value *Server) audit(writer http.ResponseWriter, request *http.Request) {
	q, err := url.ParseQuery(request.URL.RawQuery)
	if err != nil || len(request.URL.RawQuery) > 512 {
		api.Error(writer, 422, "validation_failed")
		return
	}
	filter := store.AuditQuery{Limit: 100}
	if q.Get("view") == "review" {
		filter.Review = &store.AuditReview{}
	}
	for name, values := range q {
		if len(values) != 1 || values[0] == "" {
			api.Error(writer, 422, "validation_failed")
			return
		}
		switch name {
		case "node_id":
			filter.Node = values[0]
		case "actor":
			filter.Actor = values[0]
		case "action":
			filter.Action = values[0]
		case "limit":
			filter.Limit, err = strconv.Atoi(values[0])
		case "before":
			filter.Before, err = strconv.ParseInt(values[0], 10, 64)
		case "from":
			filter.From, err = strconv.ParseInt(values[0], 10, 64)
		case "until":
			filter.Until, err = strconv.ParseInt(values[0], 10, 64)
		default:
			if !auditReviewOption(filter.Review, name, values[0]) {
				api.Error(writer, 422, "validation_failed")
				return
			}
		}
		if err != nil {
			api.Error(writer, 422, "validation_failed")
			return
		}
	}
	if !filter.Valid() {
		api.Error(writer, 422, "validation_failed")
		return
	}
	page, err := value.Store.AuditPage(request.Context(), filter)
	if errors.Is(err, store.ErrAuditSnapshot) {
		api.Error(writer, http.StatusConflict, "audit_snapshot_changed")
		return
	}
	if err != nil {
		value.storageError(writer, err)
		return
	}
	writer.Header().Set("Cache-Control", "no-store")
	if len(q) == 0 {
		api.JSON(writer, http.StatusOK, map[string]any{"valid": page.Valid, "items": page.Items})
		return
	}
	api.JSON(writer, http.StatusOK, page)
}

func (value *Server) nodeError(writer http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, nodes.ErrNotFound):
		api.Error(writer, http.StatusNotFound, "node_not_found")
	case errors.Is(err, nodes.ErrConflict):
		api.Error(writer, http.StatusConflict, "node_conflict")
	case errors.Is(err, nodes.ErrEvidenceKeyCapacity):
		api.Error(writer, http.StatusConflict, "evidence_key_history_full")
	case errors.Is(err, nodes.ErrCapacity):
		api.Error(writer, http.StatusConflict, "node_capacity_reached")
	case errors.Is(err, nodes.ErrRevoked):
		api.Error(writer, http.StatusConflict, "node_revoked")
	default:
		value.storageError(writer, err)
	}
}

func (value *Server) investigationError(writer http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrEvidenceApproval):
		api.Error(writer, http.StatusForbidden, "evidence_approval_required")
	case errors.Is(err, investigation.ErrNotFound):
		api.Error(writer, http.StatusNotFound, "record_not_found")
	case errors.Is(err, investigation.ErrConflict):
		api.Error(writer, http.StatusConflict, "record_conflict")
	case errors.Is(err, investigation.ErrSharedSource):
		api.Error(writer, http.StatusConflict, "shared_source_review_required")
	case errors.Is(err, store.ErrWriteQueueFull):
		value.storageError(writer, err)
	case value.storageInterrupted(err):
		api.Error(writer, http.StatusServiceUnavailable, "storage_interrupted")
	default:
		slog.Error("evidence_or_investigation_failed", "component", "control", "error_class", "integrity")
		value.investigationFailures.Add(1)
		api.Error(writer, http.StatusServiceUnavailable, "evidence_integrity_failed")
	}
}

func pathUUID(writer http.ResponseWriter, request *http.Request) (string, bool) {
	raw := request.PathValue("session_id")
	if !validUUID(raw) {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return "", false
	}
	return raw, true
}

func queryInt(raw string, fallback, minimum, maximum int) (int, error) {
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < minimum || value > maximum {
		return 0, errors.New("invalid integer")
	}
	return value, nil
}

func validNodeID(raw string) bool {
	if len(raw) < 1 || len(raw) > 32 || strings.TrimSpace(raw) != raw {
		return false
	}
	first := raw[0]
	if (first < 'a' || first > 'z') && (first < '0' || first > '9') {
		return false
	}
	for _, r := range raw[1:] {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return false
		}
	}
	return true
}
