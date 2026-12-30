package control

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/world"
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
	Name       string            `json:"name"`
	Label      string            `json:"label"`
	LabelEN    string            `json:"label_en"`
	TasksEN    []string          `json:"tasks_en"`
	Version    int               `json:"version"`
	ObjectKind string            `json:"object_kind"`
	Tasks      []string          `json:"tasks"`
	Roles      []job.View        `json:"roles"`
	Purchase   *job.PurchaseFlow `json:"purchase,omitempty"`
	Steps      []job.ReviewStep  `json:"steps,omitempty"`
}

func (s *Server) scenarioTemplateCatalog(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.RawQuery != "" {
		api.Error(w, 422, "validation_failed")
		return
	}
	var entries []scenarioTemplateEntry
	for _, domain := range job.Domains() {
		entry := scenarioTemplateEntry{
			Name: domain.Name, Label: domain.Title, LabelEN: domain.EnglishTitle, ObjectKind: domain.Kind,
			Tasks: domain.Tasks[:], TasksEN: domain.EnglishTasks[:], Version: job.EnterpriseVersion,
			Roles: domain.Definition("zh-CN").Roles, Steps: job.TemplateSteps(domain.Name),
		}
		if domain.Name == "purchase-review" {
			entry.Purchase = job.DefaultPurchase()
		}
		entries = append(entries, entry)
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
	Purchase  *job.PurchaseFlow  `json:"purchase,omitempty"`
	Steps     []job.ReviewStep   `json:"steps,omitempty"`
}

func (t syntheticScenarioTemplate) synthesize() (scenario.Spec, error) {
	calendar, start, err := t.Calendar.resolve(t.StartDate)
	if err != nil {
		return scenario.Spec{}, err
	}
	if t.Name == "purchase-review" {
		if t.Purchase == nil {
			t.Purchase = job.DefaultPurchase()
		}
		if t.Steps == nil {
			t.Steps = job.PurchaseSteps()
		}
	}
	return scenario.SynthesizeEnterprise(job.EnterpriseInput{
		Purchase: t.Purchase, Steps: t.Steps,
		Version: job.EnterpriseVersion, Site: t.Site, Organization: "Synthetic Demo", Industry: "technology", Size: "small", Region: "local",
		Language: t.Language, Template: t.Name, Seed: uint64(t.Seed), StartDate: t.StartDate, TimeZone: calendar.TimeZone,
		BusinessDays: calendar.BusinessDays, ClosedDates: calendar.ClosedDates,
		ScheduleDays: calendar.ScheduleDays, SnapshotMins: calendar.SnapshotMinutes, MaxEvents: 87,
		PlacementUntil: start.AddDate(0, 0, 30), Rolling: true,
	}, t.Revision)
}

func (s *Server) previewScenarioWorkflow(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var input struct {
		Template   *syntheticScenarioTemplate `json:"template,omitempty"`
		Spec       json.RawMessage            `json:"spec,omitempty"`
		Comparison *store.ScenarioComparison  `json:"comparison,omitempty"`
		Inventory  *inventoryReview           `json:"inventory,omitempty"`
	}
	if !api.DecodeJSON(w, r, &input, 2*scenario.MaxSpecBytes+2048) {
		return
	}
	if input.Inventory != nil {
		if input.Template != nil || len(input.Spec) > 0 || input.Comparison != nil {
			api.Error(w, 422, "validation_failed")
			return
		}
		reviewScenarioInventory(w, *input.Inventory)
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
		var issue *job.DefinitionError
		if input.Template != nil && errors.As(err, &issue) {
			api.JSON(w, 422, map[string]any{"error": "validation_failed", "field": issue.Field, "reason": issue.Message})
			return
		}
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
	// Custom previews return the derived calendar without maintenance labels.
	// Only synthesized templates return their original specification.
	if spec.Workflow.Enterprise != nil {
		enterprise := spec.Workflow.Enterprise
		days, err := previewCalendar(enterprise)
		if err != nil {
			api.Error(w, 422, "validation_failed")
			return
		}
		result["business_calendar"] = days
		result["calendar_input"] = map[string]any{"template": enterprise.Input.Template, "time_zone": enterprise.Input.TimeZone, "schedule_days": enterprise.Input.ScheduleDays, "snapshot_minutes": enterprise.Input.SnapshotMins}
		if input.Template == nil {
			for i := range days {
				for j := range days[i].Points {
					days[i].Points[j].Maintenance = nil
				}
			}
		}
		if enterprise.Inventory != nil {
			result["inventory_revision"] = enterprise.Inventory.Inventory.Revision
			result["inventory_sha256"] = enterprise.Inventory.SHA256
			result["inventory_bound"] = enterprise.Inventory.Inventory.Workflow != nil
		}
	}
	if input.Template != nil {
		result["spec"] = spec
	}
	api.JSON(w, 200, result)
}

// A preview and import share the CLI's canonical freeze and comparison logic.
// Import requires the operator to explicitly submit the digest they reviewed.
type inventoryReview struct {
	Base          json.RawMessage `json:"base"`
	Input         json.RawMessage `json:"input"`
	ApproveSHA256 json.RawMessage `json:"approve_sha256,omitempty"`
}

func reviewScenarioInventory(w http.ResponseWriter, request inventoryReview) {
	base, err := scenario.DecodeSpec(request.Base)
	if err != nil || base.Workflow == nil || base.Workflow.Enterprise == nil || len(request.Input) > scenario.MaxSpecBytes || scenario.CheckJSON(request.Input) != nil {
		api.Error(w, 422, "validation_failed")
		return
	}
	var input world.Input
	decoder := json.NewDecoder(bytes.NewReader(request.Input))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil {
		api.Error(w, 422, "validation_failed")
		return
	}
	site := base.Workflow.Enterprise.Input.Site
	next, frozen, err := scenario.PrepareInventory(base, input, site)
	if err != nil {
		api.Error(w, 422, "validation_failed")
		return
	}
	encoded, err := json.MarshalIndent(next, "", "  ")
	if err != nil || len(encoded)+1 > scenario.MaxSpecBytes {
		api.Error(w, 422, "validation_failed")
		return
	}
	if request.ApproveSHA256 != nil {
		var approved string
		if json.Unmarshal(request.ApproveSHA256, &approved) != nil || !scenario.ValidTokenHash(approved) {
			api.Error(w, 422, "validation_failed")
			return
		}
		if approved != frozen.SHA256 {
			api.Error(w, 409, "scenario_preflight_stale")
			return
		}
		// Only return the approved, normalized draft; no deployment is written.
		api.JSON(w, 200, map[string]any{"spec": string(encoded)})
		return
	}
	diff, err := scenario.CompareInventories(base, next, site)
	if err != nil {
		api.Error(w, 422, "validation_failed")
		return
	}
	api.JSON(w, 200, map[string]any{"approval": frozen, "diff": diff})
}
