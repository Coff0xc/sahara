package control

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/store"
)

type scenarioDesiredInput struct {
	Revision        int             `json:"revision"`
	SHA256          string          `json:"sha256"`
	ExpectedVersion *int            `json:"expected_version"`
	Rollback        bool            `json:"rollback,omitempty"`
	Standalone      bool            `json:"standalone,omitempty"`
	PreviewSHA256   json.RawMessage `json:"preview_sha256,omitempty"`
}

type scenarioLoadedInput struct {
	ScenarioID     string `json:"scenario_id"`
	Revision       int    `json:"revision"`
	SHA256         string `json:"sha256"`
	WorkflowSHA256 string `json:"workflow_sha256,omitempty"`
}

type scenarioCleanupInput struct {
	ExpectedVersion int `json:"expected_version"`
}

type scenarioCleanupReportInput struct {
	ScenarioID string `json:"scenario_id"`
	Revision   int    `json:"revision"`
	Removed    bool   `json:"removed"`
}

func (value *Server) scenarioDeploymentRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/scenario-templates", value.admin(http.HandlerFunc(value.scenarioTemplateCatalog)))
	mux.Handle("GET /api/v1/scenario-workflow-releases", value.admin(http.HandlerFunc(value.workflowCatalog)))
	mux.Handle("POST /api/v1/scenario-workflow-preview", value.admin(http.HandlerFunc(value.previewScenarioWorkflow)))
	mux.Handle("POST /api/v1/scenario-workflow-releases", value.admin(http.HandlerFunc(value.publishScenarioWorkflow)))
	mux.Handle("GET /api/v1/workflow-handoffs/{event_id}", value.admin(http.HandlerFunc(value.workflowHandoff)))
	mux.Handle("POST /api/v1/workflow-handoffs/{event_id}/revoke", value.admin(http.HandlerFunc(value.workflowHandoff)))
	mux.Handle("GET /api/v1/scenario-deployments", value.admin(http.HandlerFunc(value.scenarioDeployments)))
	mux.Handle("PUT /api/v1/scenarios/{scenario_id}/nodes/{node_id}/deployment", value.admin(http.HandlerFunc(value.assignScenarioDeployment)))
	mux.Handle("POST /api/v1/scenarios/{scenario_id}/nodes/{node_id}/revoke", value.admin(http.HandlerFunc(value.revokeScenarioDeployment)))
	mux.Handle("POST /api/v1/scenarios/{scenario_id}/nodes/{node_id}/cleanup", value.admin(http.HandlerFunc(value.requestScenarioCleanup)))
	mux.Handle("POST /internal/v1/scenario/report", value.node(http.HandlerFunc(value.reportScenarioDeployment)))
	mux.Handle("POST /internal/v1/scenario/review-status", value.node(http.HandlerFunc(value.scenarioReviewStatus)))
	mux.Handle("POST /internal/v1/scenario/cleanup-report", value.node(http.HandlerFunc(value.reportScenarioCleanup)))
}

func (value *Server) scenarioDeployments(writer http.ResponseWriter, request *http.Request) {
	items, err := value.Store.ScenarioAssignments(request.Context(), request.URL.Query().Get("scenario_id"))
	if errors.Is(err, store.ErrScenarioAssignmentInvalid) {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	if err != nil {
		value.storageError(writer, err)
		return
	}
	api.JSON(writer, http.StatusOK, map[string]any{
		"items": items, "verification_available": false,
		"verification_reason": "path evidence is not connected to scenario deployment reports",
	})
}

func (value *Server) assignScenarioDeployment(writer http.ResponseWriter, request *http.Request) {
	var input scenarioDesiredInput
	if !api.DecodeJSON(writer, request, &input, api.MaxDocumentBody) {
		return
	}
	if input.ExpectedVersion == nil || input.Standalone && input.PreviewSHA256 == nil {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	var assignment store.ScenarioAssignment
	var err error
	if input.PreviewSHA256 != nil {
		// Explicit null or a malformed digest must never fall through to
		// the legacy contract, which is only for an absent field.
		var digest string
		if json.Unmarshal(input.PreviewSHA256, &digest) != nil || digest == "" {
			api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
			return
		}
		assignment, err = value.Store.AssignReviewedScenario(request.Context(), request.PathValue("scenario_id"), request.PathValue("node_id"), input.Revision, input.SHA256, *input.ExpectedVersion, input.Rollback, input.Standalone, digest)
	} else {
		assignment, err = value.Store.AssignScenarioRelease(request.Context(), request.PathValue("scenario_id"), request.PathValue("node_id"), input.Revision, input.SHA256, *input.ExpectedVersion, input.Rollback)
	}
	switch {
	case errors.Is(err, store.ErrScenarioAssignmentInvalid):
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
	case errors.Is(err, store.ErrScenarioAssignmentConflict):
		api.Error(writer, http.StatusConflict, "scenario_assignment_conflict")
	case errors.Is(err, store.ErrScenarioAssignmentMissing):
		api.Error(writer, http.StatusNotFound, "node_not_found")
	case err != nil:
		value.storageError(writer, err)
	default:
		api.JSON(writer, http.StatusOK, assignment)
	}
}

func (value *Server) reportScenarioDeployment(writer http.ResponseWriter, request *http.Request) {
	identity, registered := identityFrom(request.Context())
	if !registered {
		api.Error(writer, http.StatusForbidden, "registered_node_required")
		return
	}
	var input scenarioLoadedInput
	if !api.DecodeJSON(writer, request, &input, api.MaxDocumentBody) {
		return
	}
	assignment, err := value.Store.ReportScenarioWorkflowLoaded(request.Context(), input.ScenarioID, identity.ID, input.Revision, input.SHA256, input.WorkflowSHA256)
	if errors.Is(err, store.ErrScenarioAssignmentMissing) {
		api.JSON(writer, http.StatusOK, map[string]any{"assigned": false, "applied": false, "verified": false})
		return
	}
	if errors.Is(err, store.ErrScenarioAssignmentInvalid) {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	if errors.Is(err, store.ErrScenarioAssignmentConflict) {
		api.Error(writer, http.StatusConflict, "scenario_report_stale")
		return
	}
	if errors.Is(err, store.ErrScenarioAssignmentRevoked) {
		api.Error(writer, http.StatusConflict, "scenario_assignment_revoked")
		return
	}
	if err != nil {
		value.storageError(writer, err)
		return
	}
	api.JSON(writer, http.StatusOK, map[string]any{"assigned": true, "assignment": assignment})
}

func (value *Server) publishScenarioWorkflow(writer http.ResponseWriter, request *http.Request) {
	var input struct {
		Spec         scenario.Spec   `json:"spec"`
		BundleSHA256 string          `json:"bundle_sha256"`
		SpecSHA256   json.RawMessage `json:"spec_sha256,omitempty"`
	}
	if !api.DecodeJSON(writer, request, &input, scenario.MaxSpecBytes+1024) {
		return
	}
	if input.Spec.Workflow != nil {
		preflight, err := scenario.PreflightRelease(input.Spec, time.Now().UTC())
		if err != nil {
			var field *job.DefinitionError
			if errors.As(err, &field) {
				api.JSON(writer, http.StatusUnprocessableEntity, map[string]any{"error": "validation_failed", "detail": field})
			} else {
				api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
			}
			return
		}
		if input.SpecSHA256 != nil {
			var expected string
			if json.Unmarshal(input.SpecSHA256, &expected) != nil || expected == "" {
				api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
				return
			}
			if expected != preflight.SpecSHA256 || !preflight.PlacementWindowValid {
				api.Error(writer, http.StatusConflict, "scenario_preflight_stale")
				return
			}
		}
	}
	release, err := value.Store.PublishWorkflow(request.Context(), input.Spec, input.BundleSHA256)
	switch {
	case errors.Is(err, store.ErrScenarioAssignmentInvalid):
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
	case errors.Is(err, store.ErrScenarioAssignmentConflict):
		api.Error(writer, http.StatusConflict, "scenario_release_conflict")
	case err != nil:
		value.storageError(writer, err)
	default:
		api.JSON(writer, http.StatusOK, release)
	}
}

func (value *Server) revokeScenarioDeployment(writer http.ResponseWriter, request *http.Request) {
	var input scenarioCleanupInput
	if !api.DecodeJSON(writer, request, &input, api.MaxDocumentBody) {
		return
	}
	if input.ExpectedVersion < 1 {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	assignment, err := value.Store.RevokeScenarioAssignment(request.Context(), request.PathValue("scenario_id"), request.PathValue("node_id"), input.ExpectedVersion)
	scenarioLifecycleResponse(writer, assignment, err)
}

func (value *Server) requestScenarioCleanup(writer http.ResponseWriter, request *http.Request) {
	var input scenarioCleanupInput
	if !api.DecodeJSON(writer, request, &input, api.MaxDocumentBody) {
		return
	}
	if input.ExpectedVersion < 1 {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	assignment, err := value.Store.RequestScenarioCleanup(request.Context(), request.PathValue("scenario_id"), request.PathValue("node_id"), input.ExpectedVersion)
	scenarioLifecycleResponse(writer, assignment, err)
}

func scenarioLifecycleResponse(writer http.ResponseWriter, assignment store.ScenarioAssignment, err error) {
	switch {
	case errors.Is(err, store.ErrScenarioAssignmentInvalid), errors.Is(err, store.ErrScenarioCleanupInvalid):
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
	case errors.Is(err, store.ErrScenarioAssignmentConflict):
		api.Error(writer, http.StatusConflict, "scenario_assignment_conflict")
	case errors.Is(err, store.ErrScenarioAssignmentMissing):
		api.Error(writer, http.StatusNotFound, "scenario_assignment_not_found")
	case err != nil:
		api.Error(writer, http.StatusInternalServerError, "storage_error")
	default:
		api.JSON(writer, http.StatusOK, assignment)
	}
}

func (value *Server) reportScenarioCleanup(writer http.ResponseWriter, request *http.Request) {
	identity, registered := identityFrom(request.Context())
	if !registered {
		api.Error(writer, http.StatusForbidden, "registered_node_required")
		return
	}
	var input scenarioCleanupReportInput
	if !api.DecodeJSON(writer, request, &input, api.MaxDocumentBody) {
		return
	}
	assignment, err := value.Store.ReportScenarioCleanup(request.Context(), input.ScenarioID, identity.ID, input.Revision, input.Removed)
	if errors.Is(err, store.ErrScenarioCleanupInvalid) {
		api.Error(writer, http.StatusConflict, "scenario_cleanup_invalid")
		return
	}
	if errors.Is(err, store.ErrScenarioAssignmentInvalid) {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	if errors.Is(err, store.ErrScenarioAssignmentMissing) {
		api.Error(writer, http.StatusNotFound, "scenario_assignment_not_found")
		return
	}
	if err != nil {
		value.storageError(writer, err)
		return
	}
	api.JSON(writer, http.StatusOK, map[string]any{"assigned": true, "cleanup": true, "assignment": assignment})
}
