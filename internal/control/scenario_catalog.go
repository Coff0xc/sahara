package control

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/store"
)

func (s *Server) workflowCatalog(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	q, err := url.ParseQuery(r.URL.RawQuery)
	bad := err != nil || len(r.URL.RawQuery) > 512
	for k, v := range q {
		if len(v) != 1 || v[0] == "" || (k != "scenario_id" && k != "revision" && k != "offset" && k != "limit") {
			bad = true
		}
	}
	revision, e1 := queryInt(q.Get("revision"), 0, 1, 1_000_000)
	offset, e2 := queryInt(q.Get("offset"), 0, 0, 1_000_000)
	limit, e3 := queryInt(q.Get("limit"), 20, 1, 100)
	if bad || e1 != nil || e2 != nil || e3 != nil {
		api.Error(w, 422, "validation_failed")
		return
	}
	page, err := s.Store.WorkflowCatalog(r.Context(), q.Get("scenario_id"), revision, offset, limit)
	if errors.Is(err, store.ErrScenarioAssignmentInvalid) {
		api.Error(w, 422, "validation_failed")
		return
	}
	if err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, 200, page)
}

// The catalog advertises the supported read-only business models and their
// task contracts. The same template names are accepted by the preview compiler.
type scenarioTemplateEntry struct {
	Name       string     `json:"name"`
	Label      string     `json:"label"`
	Version    int        `json:"version"`
	ObjectKind string     `json:"object_kind"`
	Tasks      []string   `json:"tasks"`
	Roles      []job.View `json:"roles"`
}

func (s *Server) scenarioTemplateCatalog(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.RawQuery != "" {
		api.Error(w, 422, "validation_failed")
		return
	}
	entries := []scenarioTemplateEntry{
		{Name: "artifact-search", Label: "构建制品复核", ObjectKind: "artifact", Tasks: []string{"检索构建制品", "检查构建清单", "制品复核回执"}},
		{Name: "data-catalog", Label: "数据目录复核", ObjectKind: "dataset", Tasks: []string{"检索目录条目", "检查数据字典", "数据目录复核回执"}},
		{Name: job.DeviceHandoff, Label: "设备检修交接", ObjectKind: job.DeviceOrderKind, Tasks: []string{"检索设备检修单", "核对交接班快照", "交接复核回执"}},
	}
	for i := range entries {
		entries[i].Version = job.EnterpriseVersion
		entries[i].Roles = job.ReviewDefinition().Roles
		for j := range entries[i].Roles {
			entries[i].Roles[j].Task = entries[i].Tasks[j]
		}
	}
	api.JSON(w, 200, map[string]any{"items": entries, "permission": "preview_only"})
}

// Only built-in synthetic templates are accepted. No arbitrary host,
// path, freeform content, credential material or bundle is needed to preview.
type syntheticScenarioTemplate struct {
	Name      string             `json:"name"`
	Site      string             `json:"site"`
	Revision  int                `json:"revision"`
	StartDate string             `json:"start_date"`
	Language  string             `json:"language"`
	Seed      uint32             `json:"seed"`
	Calendar  *syntheticCalendar `json:"calendar,omitempty"`
}

func (t syntheticScenarioTemplate) synthesize() (scenario.Spec, error) {
	calendar, start, err := t.Calendar.resolve(t.StartDate)
	if err != nil {
		return scenario.Spec{}, err
	}
	return scenario.SynthesizeEnterprise(job.EnterpriseInput{
		Version: job.EnterpriseVersion, Site: t.Site, Organization: "Synthetic Demo", Industry: "technology", Size: "small", Region: "local",
		Language: t.Language, Template: t.Name, Seed: uint64(t.Seed), StartDate: t.StartDate, TimeZone: calendar.TimeZone,
		BusinessDays: calendar.BusinessDays, ScheduleDays: calendar.ScheduleDays, SnapshotMins: calendar.SnapshotMinutes, MaxEvents: 87,
		PlacementUntil: start.AddDate(0, 0, 30), Rolling: true,
	}, t.Revision)
}

func (s *Server) previewScenarioWorkflow(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var input struct {
		Template   *syntheticScenarioTemplate `json:"template,omitempty"`
		Spec       json.RawMessage            `json:"spec,omitempty"`
		Comparison *store.ScenarioComparison  `json:"comparison,omitempty"`
	}
	if !api.DecodeJSON(w, r, &input, scenario.MaxSpecBytes+1024) {
		return
	}
	if input.Comparison != nil {
		if input.Template != nil || len(input.Spec) > 0 {
			api.Error(w, 422, "validation_failed")
			return
		}
		result, err := s.Store.CompareScenario(r.Context(), *input.Comparison)
		switch {
		case errors.Is(err, store.ErrScenarioAssignmentInvalid):
			api.Error(w, 422, "validation_failed")
		case errors.Is(err, store.ErrScenarioAssignmentMissing):
			api.Error(w, 404, "scenario_preview_missing")
		case errors.Is(err, store.ErrScenarioAssignmentConflict):
			api.Error(w, 409, "scenario_assignment_conflict")
		case err != nil:
			s.storageError(w, err)
		default:
			api.JSON(w, 200, result)
		}
		return
	}
	if (input.Template == nil) == (len(input.Spec) == 0) {
		api.Error(w, 422, "validation_failed")
		return
	}
	var spec scenario.Spec
	var err error
	if input.Template != nil {
		spec, err = input.Template.synthesize()
	} else {
		spec, err = scenario.DecodeSpec(input.Spec)
	}
	if err != nil || spec.Workflow == nil {
		api.Error(w, 422, "validation_failed")
		return
	}
	preview, err := scenario.PreflightRelease(spec, time.Now().UTC())
	if err != nil {
		api.Error(w, 422, "validation_failed")
		return
	}
	result := map[string]any{
		"scenario_id": preview.ScenarioID, "revision": preview.Revision, "workflow_sha256": preview.SHA256,
		"roles": len(spec.Roles), "stages": len(preview.Workflow.Stages), "links": len(preview.Workflow.Links),
		"placements": len(spec.Placements), "placement_window_valid": preview.PlacementWindowValid,
		"spec_sha256": preview.SpecSHA256,
	}
	// Only freshly synthesized public specifications may be downloaded.
	// User-supplied specifications are never reflected into the response.
	if input.Template != nil {
		days, err := previewCalendar(spec.Workflow.Enterprise)
		if err != nil {
			api.Error(w, 422, "validation_failed")
			return
		}
		result["business_calendar"] = days
		result["spec"] = spec
	}
	api.JSON(w, 200, result)
}
