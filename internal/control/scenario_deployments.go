package control

import (
	"errors"
	"net/http"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/store"
)

type scenarioDesiredInput struct {
	Revision        int    `json:"revision"`
	SHA256          string `json:"sha256"`
	ExpectedVersion *int   `json:"expected_version"`
	Rollback        bool   `json:"rollback,omitempty"`
}

type scenarioLoadedInput struct {
	ScenarioID     string `json:"scenario_id"`
	Revision       int    `json:"revision"`
	SHA256         string `json:"sha256"`
	WorkflowSHA256 string `json:"workflow_sha256,omitempty"`
}

func (value *Server) scenarioDeploymentRoutes(mux *http.ServeMux) {
	mux.Handle("POST /api/v1/scenario-workflow-releases", value.admin(http.HandlerFunc(value.publishScenarioWorkflow)))
	mux.Handle("GET /api/v1/workflow-handoffs/{event_id}", value.admin(http.HandlerFunc(value.workflowHandoff)))
	mux.Handle("POST /api/v1/workflow-handoffs/{event_id}/revoke", value.admin(http.HandlerFunc(value.workflowHandoff)))
	mux.Handle("GET /api/v1/scenario-deployments", value.admin(http.HandlerFunc(value.scenarioDeployments)))
	mux.Handle("PUT /api/v1/scenarios/{scenario_id}/nodes/{node_id}/deployment", value.admin(http.HandlerFunc(value.assignScenarioDeployment)))
	mux.Handle("POST /internal/v1/scenario/report", value.node(http.HandlerFunc(value.reportScenarioDeployment)))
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
	if input.ExpectedVersion == nil {
		api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
		return
	}
	assignment, err := value.Store.AssignScenarioRelease(request.Context(), request.PathValue("scenario_id"), request.PathValue("node_id"), input.Revision, input.SHA256, *input.ExpectedVersion, input.Rollback)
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
	if err != nil {
		value.storageError(writer, err)
		return
	}
	api.JSON(writer, http.StatusOK, map[string]any{"assigned": true, "assignment": assignment})
}

func (value *Server) publishScenarioWorkflow(writer http.ResponseWriter, request *http.Request) {
	var input struct {
		Spec         scenario.Spec `json:"spec"`
		BundleSHA256 string        `json:"bundle_sha256"`
	}
	if !api.DecodeJSON(writer, request, &input, scenario.MaxSpecBytes+1024) {
		return
	}
	if input.Spec.Workflow != nil {
		if err := input.Spec.Validate(); err != nil {
			var field *job.DefinitionError
			if errors.As(err, &field) {
				api.JSON(writer, http.StatusUnprocessableEntity, map[string]any{"error": "validation_failed", "detail": field})
			} else {
				api.Error(writer, http.StatusUnprocessableEntity, "validation_failed")
			}
			return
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
