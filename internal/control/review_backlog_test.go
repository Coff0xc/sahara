package control

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestReviewRuleBacklogExplicitDispositionAndRestart(t *testing.T) {
	f := newControlFixture(t)
	rule := reviewRule{Enabled: true, Triggers: []string{"visit"}, Task: "check_event_gap"}
	save := map[string]any{"config": rule, "confirm": true, "expected": 0}
	automationRequest(t, f, "PUT", automationURL, f.admin, save, 200)
	initial := automationStatus(t, f)
	first := automationObservation(t, f, f.node, "edge-01-http", "a")
	second := automationObservation(t, f, f.node, "edge-01-http", "b")
	var preview struct {
		Backlog reviewBacklogRange `json:"backlog"`
	}
	if err := json.Unmarshal(automationRequest(t, f, "PUT", automationURL, f.admin, map[string]any{"config": rule, "preview": true}, 200), &preview); err != nil ||
		preview.Backlog.From != initial.Rule.Cursor || preview.Backlog.Through <= initial.Rule.Cursor || preview.Backlog.Retained < 2 {
		t.Fatal("preview did not expose retained pending range", err)
	}
	save["expected"] = 1
	automationRequest(t, f, "PUT", automationURL, f.admin, save, 409)
	if got := automationStatus(t, f); got.Rule.Cursor != initial.Rule.Cursor || got.Rule.Version != 1 {
		t.Fatal("unapproved update advanced pending task cursor")
	}
	save["backlog_mode"] = "resume"
	automationRequest(t, f, "PUT", automationURL, f.admin, save, 200)
	if got := automationStatus(t, f); got.Rule.Cursor != initial.Rule.Cursor || got.Rule.Version != 2 {
		t.Fatal("explicit resume lost pending task cursor")
	}
	organizationRestart(t, f, f.config)
	completed := automationTick(t, f)
	if len(completed.Runs) != 2 || completed.Runs[0].Event != second || completed.Runs[1].Event != first || completed.Runs[0].Version != 2 || completed.Runs[1].Version != 2 {
		t.Fatal("resumed read-only tasks did not complete exactly once", completed.Runs)
	}
	if again := automationTick(t, f); len(again.Runs) != 2 || again.Rule.Cursor != completed.Rule.Cursor {
		t.Fatal("repeated tick changed committed tasks")
	}
	third := automationObservation(t, f, f.node, "edge-01-http", "c")
	var before int64
	if err := f.server.Store.DB.QueryRow("SELECT seq FROM sqlite_sequence WHERE name='siem_offsets'").Scan(&before); err != nil {
		t.Fatal(err)
	}
	fourth := automationObservation(t, f, f.node, "edge-01-http", "d")
	rule.Task = "trace_task"
	save["config"], save["expected"] = rule, 2
	automationRequest(t, f, "PUT", automationURL, f.admin, save, 409)
	save["backlog_mode"], save["backlog_reason"], save["backlog_through"] = "skip", "manual_review", before
	automationRequest(t, f, "PUT", automationURL, f.admin, save, 409)
	var through int64
	if err := f.server.Store.DB.QueryRow("SELECT seq FROM sqlite_sequence WHERE name='siem_offsets'").Scan(&through); err != nil {
		t.Fatal(err)
	}
	save["backlog_through"] = through
	automationRequest(t, f, "PUT", automationURL, f.admin, save, 200)
	if got := automationTick(t, f); got.Rule.Cursor != through || len(got.Runs) != 2 {
		t.Fatal("explicit skip changed historical results or ran discarded work")
	}
	var raw string
	if err := f.server.Store.DB.QueryRow("SELECT detail FROM audit WHERE action='review_backlog_disposition' AND json_extract(detail,'$.mode')='skip'").Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var audit struct {
		Mode     string `json:"mode"`
		Reason   string `json:"reason"`
		From     int64  `json:"from_exclusive"`
		Through  int64  `json:"through_inclusive"`
		Retained int64  `json:"retained_offsets"`
	}
	if json.Unmarshal([]byte(raw), &audit) != nil || audit.Mode != "skip" || audit.Reason != "manual_review" || audit.From != completed.Rule.Cursor || audit.Through != through || audit.Retained < 2 || strings.Contains(raw, third) || strings.Contains(raw, fourth) {
		t.Fatal("invalid bounded signed backlog audit", raw)
	}
	var calls int
	if err := f.server.Store.DB.QueryRow("SELECT count(*) FROM audit WHERE action IN ('model_call_reserved','model_call')").Scan(&calls); err != nil || calls != 0 {
		t.Fatal("read-only resume reserved model budget", err)
	}
	if ok, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !ok {
		t.Fatal("backlog disposition was not part of signed audit", err)
	}
	// A normal emergency stop preserves pending work rather than reassigning
	// it. Explicit same-scope no-model resume after restart consumes it once.
	fifth := automationObservation(t, f, f.node, "edge-01-http", "e")
	rule.Enabled = false
	automationRequest(t, f, "PUT", automationURL, f.admin, map[string]any{"config": rule, "confirm": true, "expected": 3}, 200)
	organizationRestart(t, f, f.config)
	paused := automationTick(t, f)
	if paused.Rule.Cursor != through || len(paused.Runs) != 2 || paused.Rule.Config.Enabled {
		t.Fatal("paused backlog advanced after restart")
	}
	rule.Enabled = true
	automationRequest(t, f, "PUT", automationURL, f.admin, map[string]any{"config": rule, "confirm": true, "expected": 4, "backlog_mode": "resume"}, 200)
	if got := automationTick(t, f); len(got.Runs) != 3 || got.Runs[0].Event != fifth || got.Runs[0].Version != 5 {
		t.Fatal("same-scope paused task not resumed exactly once", got.Runs)
	}
	t.Log("unapproved watermark reset denied; same-task restart resume, pinned skip, pause/restart/resume, signed disposition, zero model attempts")
}
