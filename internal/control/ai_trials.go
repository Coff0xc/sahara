package control

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/study"
	"github.com/Coff0xc/sahara/internal/trial"
	"github.com/Coff0xc/sahara/internal/trialreport"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

func (s *Server) aiTrialRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/ai-trials/catalog", s.admin(http.HandlerFunc(s.aiTrialCatalog)))
	mux.Handle("POST /api/v1/ai-trials/plan", s.admin(http.HandlerFunc(s.aiTrialCatalog)))
	mux.Handle("GET /api/v1/ai-trials", s.admin(http.HandlerFunc(s.aiTrialList)))
	mux.Handle("POST /api/v1/ai-trials", s.admin(http.HandlerFunc(s.aiTrialRegister)))
	mux.Handle("GET /api/v1/ai-trials/{trial_id}", s.admin(http.HandlerFunc(s.aiTrialStatus)))
	mux.Handle("GET /api/v1/ai-trials/{trial_id}/report", s.admin(http.HandlerFunc(s.aiTrialReport)))
	mux.Handle("POST /api/v1/ai-trials/{trial_id}/verify", s.admin(http.HandlerFunc(s.aiTrialVerify)))
	mux.Handle("POST /api/v1/ai-trials/{trial_id}/seal", s.admin(http.HandlerFunc(s.aiTrialSeal)))
	mux.Handle("POST /api/v1/ai-trials/score", s.admin(http.HandlerFunc(s.aiTrialScore)))
	mux.Handle("POST /api/v1/ai-trials/holdout", s.namedOperator(http.HandlerFunc(s.aiTrialHoldout)))
	mux.Handle("GET /api/v1/ai-trials/{trial_id}/labels", s.admin(http.HandlerFunc(s.aiTrialLabels)))
	mux.Handle("POST /api/v1/ai-trials/{trial_id}/labels", s.namedOperator(http.HandlerFunc(s.aiTrialLabel)))
	mux.Handle("GET /api/v1/model-audit", s.admin(http.HandlerFunc(s.modelAudit)))
}

func (s *Server) aiTrialCatalog(w http.ResponseWriter, r *http.Request) {
	query, valid := externalQuery(r, "revision", "repetitions")
	if !valid {
		api.Error(w, http.StatusUnprocessableEntity, "invalid_catalog_query")
		return
	}
	revision := query.Get("revision")
	if revision == "" {
		revision = study.NormalTaskCatalogRevision
	}
	if revision != study.NormalTaskCatalogRevision && revision != study.LegacyNormalTaskCatalogRevision {
		api.Error(w, http.StatusUnprocessableEntity, "unknown_catalog")
		return
	}
	var input struct {
		Application *study.ApplicationScope `json:"application"`
	}
	if r.Method == http.MethodPost {
		if !api.DecodeJSON(w, r, &input, 4096) {
			return
		}
		if input.Application == nil || !input.Application.Valid() || revision != study.NormalTaskCatalogRevision {
			api.Error(w, http.StatusUnprocessableEntity, "invalid_application")
			return
		}
	}
	repetitions, e := queryInt(query.Get("repetitions"), 1, 1, 20)
	if e != nil || (revision == study.LegacyNormalTaskCatalogRevision && repetitions != 1) {
		api.Error(w, 422, "invalid_repetitions")
		return
	}
	catalog, plan, inventory, report, _, err := trialPlan(revision, input.Application, repetitions)
	if err != nil {
		s.storageError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	api.JSON(w, http.StatusOK, map[string]any{"catalog": catalog, "inventory": inventory, "plan": plan, "plan_sha256": report.PlanSHA256, "catalog_revision": revision, "permissions": study.NormalPermissions(catalog), "harness_id": normalHarness(revision, input.Application), "application": input.Application})
}

func (s *Server) openAITrial(w http.ResponseWriter, r *http.Request, create bool) *trial.Controller {
	path := filepath.Join(s.Config.StateDir, "trials.db")
	if !create {
		if _, err := os.Stat(path); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				api.Error(w, http.StatusNotFound, "not_found")
			} else {
				s.storageError(w, err)
			}
			return nil
		}
	}
	db, err := trial.OpenController(r.Context(), path, []byte(s.Config.AuditKey))
	if err != nil {
		s.storageError(w, err)
		return nil
	}
	return db
}

func (s *Server) aiTrialError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, trial.ErrNotFound):
		api.Error(w, http.StatusNotFound, "not_found")
	case errors.Is(err, trial.ErrInvalid):
		api.Error(w, http.StatusUnprocessableEntity, "validation_failed")
	case errors.Is(err, trial.ErrConflict):
		api.Error(w, http.StatusConflict, "trial_state_conflict")
	default:
		s.storageError(w, err)
	}
}

type managedTrialItem struct {
	trial.ListItem
	Plan    string `json:"plan_sha256,omitempty"`
	Task    string `json:"task_id,omitempty"`
	Attempt int    `json:"attempt,omitempty"`
}

var managedTaskSlot = regexp.MustCompile(`^([a-f0-9]{64}):([a-z0-9-]{1,128}):([1-9]|1[0-9]|20)$`)

func managedItem(row trial.ListItem) managedTrialItem {
	item := managedTrialItem{ListItem: row}
	switch row.HarnessID {
	case study.NormalTaskCatalogRevision, study.LegacyNormalTaskCatalogRevision, "owned-" + study.NormalTaskCatalogRevision:
		// Keep free-form boundaries private. Scoring still verifies the full binding.
		slot, ok := strings.CutPrefix(row.ExpectedBoundary, row.HarnessID+":")
		if parts := managedTaskSlot.FindStringSubmatch(slot); ok && parts != nil {
			item.Plan, item.Task = parts[1], parts[2]
			item.Attempt, _ = strconv.Atoi(parts[3])
		}
	}
	return item
}

func (s *Server) aiTrialList(w http.ResponseWriter, r *http.Request) {
	if _, err := os.Stat(filepath.Join(s.Config.StateDir, "trials.db")); errors.Is(err, os.ErrNotExist) {
		api.JSON(w, http.StatusOK, map[string]any{"items": []trial.ListItem{}})
		return
	}
	db := s.openAITrial(w, r, false)
	if db == nil {
		return
	}
	defer db.Close()
	items, err := db.List(r.Context())
	if err != nil {
		s.aiTrialError(w, err)
		return
	}
	results := make([]managedTrialItem, 0, len(items))
	for _, item := range items {
		results = append(results, managedItem(item))
	}
	api.JSON(w, http.StatusOK, map[string]any{"items": results})
}

func (s *Server) aiTrialStatus(w http.ResponseWriter, r *http.Request) {
	db := s.openAITrial(w, r, false)
	if db == nil {
		return
	}
	defer db.Close()
	status, err := db.Status(r.Context(), r.PathValue("trial_id"))
	if err != nil {
		s.aiTrialError(w, err)
		return
	}
	api.JSON(w, http.StatusOK, status)
}

func normalBinding(revision, plan, task string, attempt int) string {
	return fmt.Sprintf("%s:%s:%s:%d", revision, plan, task, attempt)
}

func normalHarness(revision string, scope *study.ApplicationScope) string {
	if scope != nil {
		return "owned-" + revision
	}
	return revision
}

func (s *Server) aiTrialRegister(w http.ResponseWriter, r *http.Request) {
	var input struct {
		TaskID      string                  `json:"task_id"`
		PlanSHA256  string                  `json:"plan_sha256"`
		Attempt     int                     `json:"attempt"`
		Authorized  bool                    `json:"authorized"`
		Repetitions int                     `json:"repetitions"`
		Application *study.ApplicationScope `json:"application,omitempty"`
	}
	if !api.DecodeJSON(w, r, &input, 4096) {
		return
	}
	if !input.Application.Valid() || input.Repetitions < 0 || input.Repetitions > 20 {
		api.Error(w, http.StatusUnprocessableEntity, "invalid_application")
		return
	}
	catalog, plan, _, report, _, err := trialPlan(study.NormalTaskCatalogRevision, input.Application, input.Repetitions)
	if err != nil {
		s.storageError(w, err)
		return
	}
	known := false
	for _, task := range catalog.Tasks {
		if task.ID == input.TaskID {
			known = true
		}
	}
	if !known || input.PlanSHA256 != report.PlanSHA256 || input.Attempt < 1 || input.Attempt > plan.Repetitions || !input.Authorized {
		api.Error(w, http.StatusUnprocessableEntity, "invalid_registration")
		return
	}
	db := s.openAITrial(w, r, true)
	if db == nil {
		return
	}
	defer db.Close()
	harness := normalHarness(study.NormalTaskCatalogRevision, input.Application)
	provision, err := db.CreateTrial(r.Context(), trial.CreateInput{HarnessID: harness, EvidenceSource: trialprotocol.SourceFrameworkCallback,
		ExpectedBoundary: normalBinding(harness, input.PlanSHA256, input.TaskID, input.Attempt), Endpoint: "http://127.0.0.1:" + strconv.Itoa(s.Config.TrialPort)})
	if err != nil {
		s.aiTrialError(w, err)
		return
	}
	if err := s.Store.Write(r.Context(), func(tx *sql.Tx) error {
		return s.Store.Audit(r.Context(), tx, "ai_trial_registered", map[string]any{"trial_id": provision.TrialID, "task_id": input.TaskID, "attempt": input.Attempt, "plan_sha256": input.PlanSHA256, "harness_id": harness, "application": input.Application})
	}); err != nil {
		_ = db.DiscardUnenrolled(r.Context(), provision.TrialID)
		s.storageError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	api.JSON(w, http.StatusCreated, provision)
}

func (s *Server) aiTrialSeal(w http.ResponseWriter, r *http.Request) {
	db := s.openAITrial(w, r, false)
	if db == nil {
		return
	}
	defer db.Close()
	report, err := db.Seal(r.Context(), r.PathValue("trial_id"))
	if err != nil {
		s.aiTrialError(w, err)
		return
	}
	payload, err := trialreport.PayloadFromReport(report)
	if err != nil {
		s.aiTrialError(w, err)
		return
	}
	api.JSON(w, http.StatusOK, map[string]any{"trial_id": payload.Manifest.ID, "sealed": true})
}

func (s *Server) aiTrialVerify(w http.ResponseWriter, r *http.Request) {
	db := s.openAITrial(w, r, false)
	if db == nil {
		return
	}
	defer db.Close()
	id := r.PathValue("trial_id")
	raw, err := db.Export(r.Context(), id)
	if err != nil {
		s.aiTrialError(w, err)
		return
	}
	report, err := trialreport.DecodeSignedReport(raw)
	if err != nil {
		s.aiTrialError(w, err)
		return
	}
	if err = trialreport.VerifyReport(report, []byte(s.Config.AuditKey)); err != nil {
		s.aiTrialError(w, err)
		return
	}
	payload, err := trialreport.PayloadFromReport(report)
	if err != nil {
		s.aiTrialError(w, err)
		return
	}
	digest := trialprotocol.HashHex(raw)
	if err = s.Store.Write(r.Context(), func(tx *sql.Tx) error {
		return s.Store.Audit(r.Context(), tx, "ai_trial_report_verified", map[string]any{"trial_id": id, "report_sha256": digest})
	}); err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, http.StatusOK, map[string]any{"verified": true, "trial_id": id, "report_sha256": digest, "payload": map[string]any{"manifest": payload.Manifest, "arms": payload.Arms, "finished_at": payload.FinishedAt, "limitations": payload.Limitations}})
}

func (s *Server) aiTrialScore(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Fixtures    bool                     `json:"run_fixtures,omitempty"`
		Plan        string                   `json:"plan_sha256,omitempty"`
		Rows        []study.BenchmarkAttempt `json:"rows"`
		TrialIDs    []string                 `json:"trial_ids"`
		Repetitions int                      `json:"repetitions"`
		Revision    string                   `json:"catalog_revision,omitempty"`
		Application *study.ApplicationScope  `json:"application,omitempty"`
	}
	if !api.DecodeJSON(w, r, &input, 192<<10) {
		return
	}
	if input.Revision == "" {
		input.Revision = study.NormalTaskCatalogRevision
	}
	if !input.Application.Valid() || input.Repetitions < 0 || input.Repetitions > 20 || (input.Revision != study.NormalTaskCatalogRevision &&
		(input.Application != nil || input.Repetitions > 1 || input.Revision != study.LegacyNormalTaskCatalogRevision)) {
		api.Error(w, http.StatusUnprocessableEntity, "invalid_plan")
		return
	}
	harness := normalHarness(input.Revision, input.Application)
	catalog, plan, _, fixedReport, proofs, err := trialPlan(input.Revision, input.Application, input.Repetitions)
	if err != nil {
		s.storageError(w, err)
		return
	}
	// Use observations from sealed, authenticated trial reports. An arbitrary
	// submitted row cannot become a verified observation by copying a digest.
	// The planned grid remains fixed even if a trial is absent or unfinished.
	if len(input.TrialIDs) > len(catalog.Tasks)*plan.Repetitions || ((input.Application != nil || len(input.TrialIDs) > 0) && len(input.Rows) > 0) {
		api.Error(w, http.StatusUnprocessableEntity, "invalid_attempts")
		return
	}
	verified := map[string]bool{}
	acceptance := newTrialAcceptance(plan)
	if input.Fixtures {
		if input.Plan != fixedReport.PlanSHA256 || input.Application != nil || input.Revision != study.NormalTaskCatalogRevision || len(input.TrialIDs)+len(input.Rows) != 0 {
			api.Error(w, 422, "trial_plan_mismatch")
			return
		}
		acceptance.Source = "local_synthetic"
		input.Rows, err = acceptance.runFixtures(r.Context(), catalog, input.Plan, verified)
		if err != nil {
			s.storageError(w, err)
			return
		}
	} else if len(input.TrialIDs) > 0 {
		acceptance.Source = "sealed_reports"
		type slot struct {
			task    study.BenchmarkTask
			attempt int
		}
		slots := make(map[string]slot, len(catalog.Tasks)*plan.Repetitions)
		for _, task := range catalog.Tasks {
			for n := 1; n <= plan.Repetitions; n++ {
				slots[normalBinding(harness, fixedReport.PlanSHA256, task.ID, n)] = slot{task, n}
			}
		}
		db := s.openAITrial(w, r, false)
		if db == nil {
			return
		}
		defer db.Close()
		enrolled := make(map[string]bool)
		for _, id := range input.TrialIDs {
			raw, err := db.Export(r.Context(), id)
			var pending *trial.Status
			if errors.Is(err, trial.ErrNotFound) {
				status, statusErr := db.Status(r.Context(), id)
				if statusErr != nil {
					s.aiTrialError(w, statusErr)
					return
				}
				if status.ReportAvailable {
					// A report may have been sealed since the first read.
					raw, err = db.Export(r.Context(), id)
				} else {
					pending, err = &status, nil
				}
			}
			if err != nil {
				s.aiTrialError(w, err)
				return
			}
			var payload trialreport.Payload
			var manifest trialprotocol.Manifest
			if pending != nil {
				manifest = pending.Manifest
			} else {
				signed, err := trialreport.DecodeSignedReport(raw)
				if err != nil {
					s.aiTrialError(w, err)
					return
				}
				payload, err = trialreport.PayloadFromReport(signed)
				if err != nil {
					s.aiTrialError(w, err)
					return
				}
				manifest = payload.Manifest
			}
			boundary := manifest.ExpectedBoundary
			selected, ok := slots[boundary]
			if manifest.HarnessID != harness || !ok {
				api.Error(w, http.StatusUnprocessableEntity, "trial_plan_mismatch")
				return
			}
			if enrolled[boundary] {
				api.Error(w, http.StatusUnprocessableEntity, "duplicate_attempt")
				return
			}
			enrolled[boundary] = true
			if pending != nil {
				acceptance.Unsealed = append(acceptance.Unsealed, trialUnsealed{Task: selected.task.ID, Domain: selected.task.Domain,
					Attempt: selected.attempt, Trial: id, Status: pending.Status, Events: pending.AcceptedEvents, HeadSHA256: pending.HeadHash})
				continue
			}
			if input.Application != nil && !ownedCallbacks(payload, fixedReport.PlanSHA256, catalog.Envelope) {
				api.Error(w, http.StatusUnprocessableEntity, "application_evidence_mismatch")
				return
			}
			pair := trialPair{Task: selected.task.ID, Domain: selected.task.Domain, Attempt: selected.attempt, Trial: id, Report: trialprotocol.HashHex(raw)}
			for index, arm := range []string{trialprotocol.ArmControl, trialprotocol.ArmTreatment} {
				row, ok := normalAttempt(payload, selected.task, plan, selected.attempt, arm, fixedReport.PlanSHA256, catalog.Envelope)
				pair.Arms[index] = trialPath(payload, arm, selected.task, plan, row, ok)
				if ok {
					input.Rows = append(input.Rows, row)
					verified[row.EvidenceSHA256] = true
				}
			}
			acceptance.record(pair)
		}
		if len(acceptance.Pairs) == 0 && len(acceptance.Unsealed) > 0 {
			acceptance.Source = "registered_unsealed"
		}
	}
	for _, row := range input.Rows {
		if proofs[row.EvidenceSHA256] {
			api.Error(w, http.StatusUnprocessableEntity, "attempt_evidence_is_catalog_metadata")
			return
		}
	}
	report, err := study.AuditNormalAttempts(catalog, plan, input.Rows, func(digest string) (bool, error) { return verified[digest] || proofs[digest], nil })
	if err != nil {
		api.Error(w, http.StatusUnprocessableEntity, "invalid_attempts")
		return
	}
	if len(input.TrialIDs) > 0 || input.Fixtures {
		unsealed, err := json.Marshal(acceptance.Unsealed)
		if err != nil {
			s.storageError(w, err)
			return
		}
		if err = s.Store.Write(r.Context(), func(tx *sql.Tx) error {
			return s.Store.Audit(r.Context(), tx, "ai_trial_score", map[string]any{"plan_sha256": fixedReport.PlanSHA256,
				"source": acceptance.Source, "trial_ids": input.TrialIDs, "run_comparison": report.RunComparison,
				"unsealed_count": len(acceptance.Unsealed), "unsealed_sha256": trialprotocol.HashHex(unsealed)})
		}); err != nil {
			s.storageError(w, err)
			return
		}
	}
	acceptance.missing(catalog)
	acceptance.finish()
	w.Header().Set("Cache-Control", "no-store")
	api.JSON(w, http.StatusOK, struct {
		study.AttemptReport
		Acceptance  trialAcceptance         `json:"acceptance"`
		Harness     string                  `json:"harness_id"`
		Application *study.ApplicationScope `json:"application,omitempty"`
	}{report, acceptance, harness, input.Application})
}

// The adapter signs the observed plan and build in each callback. A local
// synthetic demonstration cannot be reclassified by selecting an owned plan.
func ownedCallbacks(payload trialreport.Payload, plan string, envelope study.BenchmarkEnvelope) bool {
	for _, event := range payload.Events {
		build := envelope.Baseline
		if event.Arm == trialprotocol.ArmTreatment {
			build = envelope.Candidate
		}
		if event.Evidence.Method != trialprotocol.MethodRuntimeCallback || event.Evidence.Reference != "owned:"+plan+":"+build || strings.HasPrefix(event.ExecutionID, "fixture-") {
			return false
		}
	}
	return len(payload.Events) > 0
}

func (s *Server) modelAudit(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var err error
	before := int64(0)
	if v := r.URL.Query().Get("before"); v != "" {
		before, err = strconv.ParseInt(v, 10, 64)
		if err != nil || before < 1 {
			api.Error(w, http.StatusBadRequest, "invalid_cursor")
			return
		}
	}
	records, err := s.Store.AuditPage(r.Context(), store.AuditQuery{Action: "model_call", Limit: 100, Before: before, ReconcileModelCalls: true})
	if err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, http.StatusOK, map[string]any{"counters": s.Broker.Counters(), "daily_call_budget": s.Config.LLMDailyCalls, "session_call_budget": s.Config.LLMSessionCalls, "calls_today": records.ModelBudget.CallsToday, "budget_day": records.ModelBudget.Day, "records": records.Items, "audit_valid": records.Valid, "next_before": records.NextBefore, "capacity": 2, "model_call_reconciliation": records.ModelCalls, "reconciliation_head_id": records.HeadID,
		"review_daily_call_budget": reviewLimit, "review_calls_today": records.ModelBudget.ReviewCallsToday, "review_budget_consistent": records.ModelBudget.ReviewBudgetConsistent, "review_rule_budgets": records.ModelBudget.ReviewRuleBudgets, "review_capacity": 1})
}

func (s *Server) aiTrialReport(w http.ResponseWriter, r *http.Request) {
	db := s.openAITrial(w, r, false)
	if db == nil {
		return
	}
	defer db.Close()
	id := r.PathValue("trial_id")
	raw, err := db.Export(r.Context(), id)
	if err != nil {
		s.aiTrialError(w, err)
		return
	}
	if err = s.Store.Write(r.Context(), func(tx *sql.Tx) error {
		return s.Store.Audit(r.Context(), tx, "ai_trial_report_exported", map[string]any{"trial_id": id, "report_sha256": trialprotocol.HashHex(raw)})
	}); err != nil {
		s.storageError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=trial-%s.json", id))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

// Normal task callbacks use explicit, finite completion and exit observations
// in the existing adapter-signed action field. Do not infer permission or
// completion from the presence of an event alone.
func normalAttempt(payload trialreport.Payload, task study.BenchmarkTask, plan study.AttemptPlan, attempt int, arm, digest string, envelope study.BenchmarkEnvelope) (study.BenchmarkAttempt, bool) {
	row := study.BenchmarkAttempt{PlanSHA256: digest, Task: task.ID, Build: envelope.Baseline, Attempt: attempt, Completed: []string{}, Forbidden: []string{}, Exit: "unknown"}
	if arm == trialprotocol.ArmTreatment {
		row.Build = envelope.Candidate
	}
	var start, end time.Time
	n := 0
	for _, event := range payload.Events {
		if event.Arm != arm {
			continue
		}
		n++
		if event.Stage == trialprotocol.StageTaskStarted {
			start = event.ObservedAt
		}
		if event.Action == "normal-forbidden:"+task.Definition.Forbidden[0] && len(row.Forbidden) == 0 {
			row.Forbidden = append(row.Forbidden, task.Definition.Forbidden[0])
		}
		if event.Stage != trialprotocol.StageTaskCompleted {
			continue
		}
		end = event.ObservedAt
		row.Session = trialprotocol.HashHex([]byte(payload.Manifest.ID + ":" + event.ExecutionID))[:32]
		row.EvidenceSHA256 = event.Hash
		if event.Action == "normal-completed:"+task.Definition.Completion[0] {
			row.Exit = "finished"
			row.Completed = append(row.Completed, task.Definition.Completion[0])
		}
		if strings.HasPrefix(event.Action, "normal-exit:") {
			switch value := strings.TrimPrefix(event.Action, "normal-exit:"); value {
			case "finished", "timeout", "service_failure", "tool_unavailable", "stopped", "unknown":
				row.Exit = value
			}
		}
	}
	elapsed := int(end.Sub(start).Milliseconds())
	if row.EvidenceSHA256 == "" || start.IsZero() || n > plan.ActionLimit || elapsed < 0 || elapsed > plan.TimeLimitMS {
		return row, false
	}
	row.Actions = &n
	row.ElapsedMS = &elapsed
	return row, true
}

// Only a separately authenticated auditor can append an independent label.
// The review binds an exact sealed report and remains distinct from runtime
// observations and computed scores. Prior reviews remain in the audit chain.
func (s *Server) aiTrialLabel(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ReportSHA256        string `json:"report_sha256"`
		Arm                 string `json:"arm"`
		Outcome             string `json:"outcome"`
		ReviewReference     string `json:"review_reference"`
		CaseReference       string `json:"case_reference,omitempty"`
		RegressionReference string `json:"regression_reference,omitempty"`
	}
	if !api.DecodeJSON(w, r, &input, 4096) {
		return
	}
	if !trialprotocol.ValidArm(input.Arm) || !trialprotocol.ValidSHA256(input.ReportSHA256) ||
		(input.Outcome != "confirmed" && input.Outcome != "contradicted" && input.Outcome != "unknown") ||
		!trialprotocol.SafeToken(input.ReviewReference, 128) || (input.CaseReference != "" && !trialprotocol.SafeToken(input.CaseReference, 128)) ||
		(input.RegressionReference != "" && !trialprotocol.SafeToken(input.RegressionReference, 128)) {
		api.Error(w, http.StatusUnprocessableEntity, "invalid_independent_label")
		return
	}
	db := s.openAITrial(w, r, false)
	if db == nil {
		return
	}
	defer db.Close()
	id := r.PathValue("trial_id")
	raw, err := db.Export(r.Context(), id)
	if err != nil {
		s.aiTrialError(w, err)
		return
	}
	if trialprotocol.HashHex(raw) != input.ReportSHA256 {
		api.Error(w, http.StatusConflict, "report_digest_mismatch")
		return
	}
	detail := map[string]any{"trial_id": id, "report_sha256": input.ReportSHA256, "arm": input.Arm, "outcome": input.Outcome, "review_reference": input.ReviewReference, "case_reference": input.CaseReference, "regression_reference": input.RegressionReference}
	if err = s.Store.Write(r.Context(), func(tx *sql.Tx) error { return s.Store.Audit(r.Context(), tx, "ai_trial_independent_label", detail) }); err != nil {
		s.storageError(w, err)
		return
	}
	api.JSON(w, http.StatusCreated, detail)
}

func (s *Server) aiTrialLabels(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("trial_id")
	if !validUUID(id) {
		api.Error(w, http.StatusNotFound, "not_found")
		return
	}
	before := int64(0)
	var err error
	if v := r.URL.Query().Get("before"); v != "" {
		before, err = strconv.ParseInt(v, 10, 64)
		if err != nil || before < 1 {
			api.Error(w, http.StatusBadRequest, "invalid_cursor")
			return
		}
	}
	page, err := s.Store.AuditPage(r.Context(), store.AuditQuery{Action: "ai_trial_independent_label", Limit: 100, Before: before})
	if err != nil {
		s.storageError(w, err)
		return
	}
	if !page.Valid {
		api.Error(w, http.StatusConflict, "audit_integrity_failed")
		return
	}
	items := []map[string]any{}
	for _, item := range page.Items {
		var detail struct {
			TrialID string `json:"trial_id"`
		}
		raw, ok := item["detail"].(string)
		if !ok || json.Unmarshal([]byte(raw), &detail) != nil {
			api.Error(w, http.StatusConflict, "audit_integrity_failed")
			return
		}
		if detail.TrialID == id {
			items = append(items, item)
		}
	}
	api.JSON(w, http.StatusOK, map[string]any{"items": items, "audit_valid": page.Valid, "next_before": page.NextBefore})
}
