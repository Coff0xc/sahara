package control

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/agentmark"
	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/risk"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

func TestSamplingSeparatesRetentionAndQueue(t *testing.T) {
	f := newControlFixture(t)
	key := strings.Repeat("a", 64)
	for range 100 {
		insertSyntheticSearchEvent(t, f, key)
	}
	db := f.server.Store.DB
	var id string
	if err := db.QueryRow("SELECT id FROM sessions WHERE session_key=?", key).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE events SET signals='["job_revised","scanner"]' WHERE session_id=? AND seq=5`, id); err != nil {
		t.Fatal(err)
	}
	check := func(missing int) {
		t.Helper()
		r, err := f.server.reviewSession(t.Context(), id, 0, nil, false, "auto", 0, 0)
		if err != nil || r.Sample != 64 || r.Retained != 100-missing || r.Steps != 100 || slices.Contains(r.Tasks, "check_event_gap") != (missing > 0) {
			t.Fatal(r, err)
		}
		if missing == 0 && (r.Landmarks["revision"] != 5 || r.Automation != "indicator" || r.Pending != 9 || r.Sync != "pending") {
			t.Fatal(r)
		}
	}
	if err := f.server.Store.Heartbeat(t.Context(), "edge-01-http", 9); err != nil {
		t.Fatal(err)
	}
	check(0)
	if _, err := db.Exec(`DELETE FROM events WHERE session_id=? AND seq<=36`, id); err != nil {
		t.Fatal(err)
	}
	check(36)
}

func TestCaseGroupingRechecksBothSnapshotsAndWithdraws(t *testing.T) {
	f := newControlFixture(t)
	analyst := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Analyst))
	open := func(key string) casework.Case {
		c, err := f.server.Store.OpenCase(t.Context(), insertSyntheticSearchEvent(t, f, strings.Repeat(key, 64)))
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	a, b := open("a"), open("b")
	path := "/api/v1/cases/" + a.ID
	change := store.GroupReview{Action: "merge", Reason: "material_overlap", Source: b.ID}
	post := func(token string, status int) store.GroupPreview {
		t.Helper()
		r := f.request(t, "POST", path+"/reviews?group=1", token, change)
		var p store.GroupPreview
		if r.Code != status || status == 200 && json.Unmarshal(r.Body.Bytes(), &p) != nil {
			t.Fatalf("%d %s", r.Code, r.Body)
		}
		return p
	}
	post(f.node, 401)
	p := post(analyst, 200)
	if len(p.Changes) != 1 || p.Applied {
		t.Fatal(p)
	}
	change.Confirm, change.Digest = true, p.Digest
	second := insertSyntheticSearchEvent(t, f, strings.Repeat("b", 64))
	post(analyst, 409)
	change.Confirm, change.Digest = false, ""
	p = post(analyst, 200)
	if len(p.Changes) != 2 || !slices.Contains(p.Changes, second) {
		t.Fatal(p)
	}
	change.Confirm, change.Digest = true, p.Digest
	if p = post(analyst, 200); !p.Applied || p.Revision != 3 {
		t.Fatal(p)
	}
	summary := func(want int) {
		t.Helper()
		var snapshot struct {
			casework.Snapshot
			Summary []caseSentence `json:"summary"`
		}
		r := f.request(t, "GET", path+"?findings=1", analyst, nil)
		if json.Unmarshal(r.Body.Bytes(), &snapshot) != nil || len(snapshot.Related) != want || len(snapshot.Edges) != 0 || len(snapshot.Facts) != 1 {
			t.Fatal(r.Body)
		}
		links, withdrawals := 0, 0
		for _, line := range snapshot.Summary {
			if line.Code == "manual" || line.Code == "withdrawn" {
				if line.ReviewID == "" || !slices.ContainsFunc(snapshot.Reviews, func(v casework.Review) bool { return v.ID == line.ReviewID && v.Revision <= line.Revision }) {
					t.Fatal("unbound manual decision", line)
				}
				if line.Code == "withdrawn" {
					withdrawals++
				}
			}
			if line.Code == "manual" {
				links++
			}
			for _, id := range line.Events {
				if !slices.ContainsFunc(append(slices.Clone(snapshot.Facts), snapshot.Related...), func(f casework.Fact) bool { return f.ID == id }) {
					t.Fatal("unbound sentence", line)
				}
			}
		}
		if links != want || withdrawals != 2-want {
			t.Fatal(snapshot.Summary)
		}
	}
	summary(2)
	change = store.GroupReview{Action: "split", Reason: "independent_activity", Source: b.ID}
	p = post(analyst, 200)
	if p.Hidden != 2 {
		t.Fatal(p)
	}
	change.Confirm, change.Digest = true, p.Digest
	post(analyst, 200)
	summary(0)
	if ok, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !ok {
		t.Fatal(err)
	}
}

func TestLearningReplayWithNormalHoldout(t *testing.T) {
	f := newControlFixture(t)
	sessions := learningExamples(t, f, false)
	if _, err := f.server.Store.DB.Exec("UPDATE events SET created=created-700"); err != nil {
		t.Fatal(err)
	}
	// Replay a reviewed normal task after the training cutoff without
	// including any of its events in the four-source training interval.
	extra := make([]string, 3)
	db := f.server.Store.DB
	for i, key := range []string{"b", "c", "d"} {
		id := insertSyntheticSearchEvent(t, f, strings.Repeat(key, 64))
		if err := db.QueryRow("SELECT session_id FROM events WHERE id=?", id).Scan(&extra[i]); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("UPDATE sessions SET transport=(SELECT transport FROM sessions WHERE id=?) WHERE id=?", sessions[i], extra[i]); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("UPDATE events SET created=?,signals=(SELECT signals FROM events WHERE session_id=?) WHERE id=?", time.Now().Unix()-20+int64(i)*4, sessions[i], id); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("INSERT INTO event_evidence SELECT ?,node_id,'fixture',? FROM event_evidence v JOIN events e ON e.id=v.event_id WHERE e.session_id=?", id, strings.Repeat("a", 32), sessions[i]); err != nil {
			t.Fatal(err)
		}
	}
	v := learningValidation{Cutoff: time.Now().Unix() - 500, Tasks: []reviewedTask{{Sessions: extra, Actor: "script", Role: "ops", Template: "report", Version: "v1", Outcome: "inspection", Seconds: 32}}}
	body := map[string]any{"action": "validate", "confirm": true, "expected": 0, "validation": v}
	var r validationReport
	if err := json.Unmarshal(automationRequest(t, f, "POST", learningURL, f.admin, body, 200), &r); err != nil || r.Training != 12 || r.Normal != 1 || len(r.Quality) != 1 || r.Quality[0].False != 1 || r.Quality[0].Seconds != 32 || r.Quality[0].PerThousand == nil || *r.Quality[0].PerThousand != 1000 || r.Actors["script"].NormalHits != 1 {
		t.Fatal(r, err)
	}
	v.Tasks = append(v.Tasks, v.Tasks[0])
	body["validation"] = v
	automationRequest(t, f, "POST", learningURL, f.admin, body, 422)
}

func TestShiftBaselineExcludesNewReleaseAndGaps(t *testing.T) {
	start := time.Date(2026, 2, 9, 9, 0, 0, 0, time.UTC)
	var windows = []reviewedWindow{{}}
	var v learningValidation
	for i := 0; i < 5; i++ {
		v.Tasks = append(v.Tasks, reviewedTask{Role: "ops", Version: "v1", Template: "purchase", Outcome: "inspection"})
		windows = append(windows, reviewedWindow{first: agentmark.Observation{At: float64(start.AddDate(0, 0, 7*i).Unix()), Node: "A", Protocol: "ssh"}, steps: 4, eligible: true})
	}
	windows[4].steps = 50
	v.Tasks[3].Cycle = "outage"
	windows[5].steps = 16
	windows[5].test = true
	if b := v.baseline(5, windows); b.Status != "flagged" || b.Median != 4 || !slices.Equal(b.References, []int{1, 2, 3}) {
		t.Fatal(b)
	}
	v.Tasks[4].Version = "v2"
	if b := v.baseline(5, windows); b.Status != "new_version" || b.Threshold != 0 {
		t.Fatal(b)
	}
	v.Tasks[4].Version = "v1"
	v.Tasks[0].Cycle = "holiday"
	if b := v.baseline(5, windows); b.Status != "low_sample" || b.Threshold != 0 {
		t.Fatal(b)
	}
}

func TestShiftValidationUsesIndependentLocalWindows(t *testing.T) {
	f := newControlFixture(t)
	sessions := learningExamples(t, f, false)
	// Local Friday 23:00 through Saturday 01:00 are one overnight shift.
	start := time.Date(2025, 3, 7, 15, 0, 0, 0, time.UTC)
	v := learningValidation{Offset: 480, Shifts: []int{6, 14, 22}, Cutoff: start.AddDate(0, 0, 20).Unix()}
	prior := false
	for i, id := range sessions {
		if i%3 != 0 {
			continue
		}
		at := start.AddDate(0, 0, i/3*7)
		if i == 9 {
			at = at.Add(2 * time.Hour)
		}
		if _, err := f.server.Store.DB.Exec("UPDATE events SET created=? WHERE session_id=?", at.Unix(), id); err != nil {
			t.Fatal(err)
		}
		v.Tasks = append(v.Tasks, reviewedTask{Sessions: []string{id}, Role: "ops", Template: "report", Version: "v3", Actor: "mixed", Outcome: "normal"})
	}
	v.Tasks[3].Outcome = "confirmed"
	v.Tasks[3].Prior = &prior
	last := sessions[9]
	db := f.server.Store.DB
	for j := 2; j <= 5; j++ {
		id := uuid.NewString()
		if _, err := db.Exec(`INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
SELECT ?,session_id,?,created+?,'job_submit','POST','[]',state,score,response FROM events WHERE session_id=? AND seq=1`, id, j, j, last); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO event_evidence VALUES(?,'lab-west','fixture',?)`, id, strings.Repeat("e", 32)); err != nil {
			t.Fatal(err)
		}
		if j == 5 {
			d := risk.Assess(id, 403, "unchanged", []string{job.Denied})
			raw, _ := json.Marshal(d)
			if _, err := db.Exec("INSERT INTO event_risk VALUES(?,?)", id, string(raw)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := db.Exec("UPDATE sessions SET steps=5 WHERE id=?", last); err != nil {
		t.Fatal(err)
	}
	read := func() validationReport {
		t.Helper()
		var r validationReport
		body := map[string]any{"action": "validate", "confirm": true, "expected": 0, "validation": v}
		if err := json.Unmarshal(automationRequest(t, f, "POST", learningURL, f.admin, body, 200), &r); err != nil || len(r.Baselines) != 1 {
			t.Fatal(r, err)
		}
		return r
	}
	r := read()
	b := r.Baselines[0]
	if b.Shift != 22 || b.LocalDay != "2025-03-28" || b.Status != "flagged" || len(b.History) != 3 || b.History[2].Day != "2025-03-21" || r.Shifts[22].Additional != 1 || r.Shifts[22].Found != 1 || r.Actors["mixed"].Denied != 1 || r.Actors["mixed"].Abstained != 1 {
		t.Fatal(r, b)
	}
	if _, err := db.Exec("UPDATE events SET created=? WHERE session_id=?", start.Unix()+3600, sessions[3]); err != nil {
		t.Fatal(err)
	}
	r = read()
	if r.Baselines[0].Status != "low_sample" || len(r.Baselines[0].History) != 2 || r.Shifts[22].Scored != 0 || r.Shifts[22].Abstained != 1 || r.Shifts[22].AllConfirmed != 1 {
		t.Fatal(r)
	}
	if _, err := db.Exec("UPDATE events SET created=created+21600 WHERE session_id=? AND seq=5", last); err != nil {
		t.Fatal(err)
	}
	if r = read(); r.Baselines[0].Status != "cross_shift" {
		t.Fatal(r)
	}
	v.Shifts = []int{6, 6}
	automationRequest(t, f, "POST", learningURL, f.admin, map[string]any{"action": "validate", "confirm": true, "expected": 0, "validation": v}, 422)
}

func seedFindingsDenial(t *testing.T, f *controlFixture, event string) risk.Decision {
	t.Helper()
	db := f.server.Store.DB
	if _, err := db.Exec(`UPDATE events SET target=?,signals='["job_denied"]',response=json_set(response,'$.status',403) WHERE id=?`, job.Submit, event); err != nil {
		t.Fatal(err)
	}
	d := risk.Assess(event, 403, "unchanged", []string{job.Denied})
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE event_risk SET decision=? WHERE event_id=?", string(raw), event); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestSummaryRequiresEventBoundUnchangedDecision(t *testing.T) {
	f := newControlFixture(t)
	c := queueCase(t, f)
	db := f.server.Store.DB
	d := seedFindingsDenial(t, f, c.Anchor)
	check := func(decision *risk.Decision, proven bool) {
		t.Helper()
		if decision == nil {
			if _, err := db.Exec("DELETE FROM event_risk WHERE event_id=?", c.Anchor); err != nil {
				t.Fatal(err)
			}
		} else {
			raw, err := json.Marshal(decision)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec("INSERT INTO event_risk(event_id,decision) VALUES(?,?) ON CONFLICT(event_id) DO UPDATE SET decision=excluded.decision", c.Anchor, string(raw)); err != nil {
				t.Fatal(err)
			}
		}
		var snap struct {
			casework.Snapshot
			Summary []caseSentence `json:"summary"`
		}
		r := f.request(t, "GET", "/api/v1/cases/"+c.ID+"?findings=1", f.admin, nil)
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &snap) != nil || len(snap.Facts) != 1 {
			t.Fatal(r.Code, r.Body)
		}
		fact := snap.Facts[0]
		var impact, retest, gap bool
		for _, line := range snap.Summary {
			if line.Revision != snap.Case.Revision {
				t.Fatal("stale sentence", line)
			}
			switch line.Code {
			case "denied_unchanged":
				if line.Kind != "impact" || !slices.Equal(line.Events, []string{c.Anchor}) || fact.ID != c.Anchor ||
					fact.Decision != "validated_write_denied" || fact.Risk != "high" || fact.RiskVersion != risk.Version {
					t.Fatal("unbound unchanged claim", line, fact)
				}
				impact = true
			case "retest":
				retest = true
			case "permission_decision_missing":
				gap = line.Kind == "unknown" && line.Gap != nil && line.Gap.Event == c.Anchor
			}
		}
		if impact != proven || retest != proven || gap == proven {
			t.Fatalf("expected verified=%t for %v, got %+v", proven, decision, snap.Summary)
		}
	}
	check(&d, true)
	for _, change := range []func(*risk.Decision){
		func(v *risk.Decision) { v.Outcome = "" },
		func(v *risk.Decision) { v.Source = "historical_alert" },
		func(v *risk.Decision) { v.Level = "medium" },
		func(v *risk.Decision) { v.Version = "legacy" },
		func(v *risk.Decision) { v.EventID = "another-event" },
	} {
		bad := d
		change(&bad)
		check(&bad, false)
	}
	check(nil, false)
	// The latest authorized view must stop carrying a statement after
	// retention or a change of analyst permissions.
	check(&d, true)
	key := provisionTestOperator(t, f, operator.Analyst)
	token := loginTestOperator(t, f, key)
	path := "/api/v1/cases/" + c.ID + "?findings=1"
	if _, err := db.Exec("DELETE FROM events WHERE id=?", c.Anchor); err != nil {
		t.Fatal(err)
	}
	r := f.request(t, "GET", path, token, nil)
	var snap struct {
		casework.Snapshot
		Summary []caseSentence `json:"summary"`
	}
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &snap) != nil || len(snap.Facts) != 0 || !slices.ContainsFunc(snap.Summary, func(l caseSentence) bool {
		return l.Code == "anchor_missing" && l.Gap != nil && l.Gap.Event == c.Anchor
	}) ||
		slices.ContainsFunc(snap.Summary, func(l caseSentence) bool { return l.Kind != "unknown" || len(l.Events) != 0 }) {
		t.Fatal(r.Code, r.Body)
	}
	edit := operator.Mutation{ID: "test-analyst", Action: "role", Role: operator.Auditor, Revision: 1}
	if _, err := f.server.operatorRegistry().Apply(t.Context(), edit, time.Now()); err != nil {
		t.Fatal(err)
	}
	if r = f.request(t, "GET", path, token, nil); r.Code != 401 {
		t.Fatal(r.Code)
	}
	if r = f.request(t, "GET", path, loginTestOperator(t, f, key), nil); r.Code != 403 || strings.Contains(r.Body.String(), c.Anchor) {
		t.Fatal(r.Code, r.Body)
	}
}

func TestSummaryBindsCounterevidenceAndConflictingSnapshots(t *testing.T) {
	s := casework.Snapshot{Case: casework.Case{Anchor: "issuer", Revision: 2}, Edges: []casework.Edge{{Origin: "issuer", Destination: "redeemed"}}}
	proof := func(revision, status int) *casework.BusinessProof {
		return &casework.BusinessProof{Asset: "asset-a", Site: "lab", Generation: 1, Revision: revision, State: "approved", ReplyStatus: status}
	}
	s.Facts = []casework.Fact{
		{ID: "issuer", Session: "a", Business: proof(1, 200)},
		{ID: "redeemed", Session: "b", Sequence: 1, Business: proof(2, 200)},
		{ID: "retry", Session: "b", Decision: "input_did_not_match", Sequence: 2, Business: proof(1, 409)},
		{ID: "observe", Session: "b", Decision: "read_only_action", Sequence: 3},
		{ID: "denied", Session: "b", Decision: "validated_write_denied", RiskVersion: risk.Version, Risk: "high", Sequence: 4, Stages: []string{"attempt", "denial"}, Business: proof(2, 403)},
	}
	s.Facts[2].Business.State = "withdrawn"
	s.Findings = casework.Evaluate(s.Facts, s.Edges, nil)
	want := map[string][]string{"handoff_denial": {"issuer", "redeemed", "denied"}, "revision_conflict": {"issuer", "retry"}, "unmatched_input": {"retry"}, "read_only": {"observe"}}
	for _, line := range caseSummary(s) {
		if refs, ok := want[line.Code]; ok {
			if !slices.Equal(refs, line.Events) || line.Revision != 2 || line.Code == "handoff_denial" && line.RuleVersion != casework.RuleVersion {
				t.Fatal(line)
			}
			delete(want, line.Code)
		}
	}
	if len(want) > 0 {
		t.Fatal(want)
	}
	s.Facts[4].Business.ReplyStatus = 200
	lines := caseSummary(s)
	if !slices.ContainsFunc(lines, func(l caseSentence) bool { return l.Code == "decision_conflict" }) || slices.ContainsFunc(lines, func(l caseSentence) bool { return l.Code == "handoff_denial" || l.Kind == "impact" }) {
		t.Fatal(lines)
	}
}

// Record one review before redemption and one after redemption. Removing
// the second receipt leaves the original review as the only record of it.
func comparisonReviews(t *testing.T, f *controlFixture) (string, string) {
	t.Helper()
	db := f.server.Store.DB
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	event := func(key, target string, signals ...string) string {
		t.Helper()
		id := insertSyntheticSearchEvent(t, f, strings.Repeat(key, 64))
		raw, err := json.Marshal(signals)
		if err != nil {
			t.Fatal(err)
		}
		exec("UPDATE events SET target=?,signals=? WHERE id=?", target, string(raw), id)
		return id
	}
	issue := func(key string) string {
		event(key, job.Open, job.Offered)
		id := event(key, job.Preview, job.Matched, job.SSHOffered)
		exec(`INSERT INTO workflow_handoffs(proof,node_id,destination,policy_scope,origin_event,expires_at,from_http)
 VALUES(?,'edge-01','ssh','site',?,?,1)`, strings.Repeat(key, 64), id, time.Now().Unix()+600)
		return id
	}
	redeem := func(key, id string) string {
		dest := event(key, job.Open, job.Offered, job.SSHJoined)
		exec("UPDATE sessions SET transport='ssh',sensor_id='edge-01-ssh' WHERE id=(SELECT session_id FROM events WHERE id=?)", dest)
		exec("UPDATE workflow_handoffs SET redeemed_event=? WHERE origin_event=?", dest, id)
		return dest
	}
	oldOrigin := issue("e")
	oldDest := redeem("f", oldOrigin)
	cfg := reviewRule{Enabled: true, Task: "trace_task", Triggers: []string{"workflow"}}
	automationRequest(t, f, "PUT", automationURL, f.admin, map[string]any{"config": cfg, "expected": 0, "confirm": true}, 200)
	newOrigin := issue("d")
	event("e", job.Preview, job.Changed)
	runs := automationTick(t, f).Runs
	var seenNew, seenOld bool
	for _, r := range runs {
		if r.Event == newOrigin && slices.Contains(r.Result.TaskGaps, "issued_only") {
			seenNew = true
		}
		if len(r.Result.Handoffs) == 1 && r.Result.Handoffs[0].Destination == oldDest && r.Result.Protocol == "http" {
			seenOld = true
		}
	}
	if !seenNew || !seenOld {
		t.Fatal(runs)
	}
	newDest := redeem("b", newOrigin)
	exec("DELETE FROM events WHERE id=?", oldDest)
	return newOrigin + " → " + newDest, oldOrigin + " → " + oldDest
}

func TestFindingsBrowser(t *testing.T) {
	py := os.Getenv("SAHARA_UI_PYTHON")
	if py == "" {
		t.Skip("set SAHARA_UI_PYTHON for interactive findings")
	}
	f := newControlFixture(t)
	target := queueCase(t, f)
	source, err := f.server.Store.OpenCase(t.Context(), insertSyntheticSearchEvent(t, f, strings.Repeat("c", 64)))
	if err != nil {
		t.Fatal(err)
	}
	seedFindingsDenial(t, f, target.Anchor)
	added, removed := comparisonReviews(t, f)
	sessions := learningExamples(t, f, false)
	validation, _ := json.Marshal(learningValidation{Cutoff: time.Now().Unix() - 340, Tasks: []reviewedTask{{Sessions: sessions[9:], Role: "ops", Actor: "script", Template: "transfer", Version: "v1", Outcome: "inspection"}}})
	site := httptest.NewServer(f.server.Handler)
	defer site.Close()
	runOpsConsole(t, py, `
import os
from playwright.sync_api import sync_playwright,expect
url,admin,target,source=input(),input(),input(),input()
added,removed,anchor,version=input(),input(),input(),input()
validation=input()
with sync_playwright() as p:
 b=p.chromium.launch(executable_path=os.environ.get("SAHARA_UI_CHROMIUM"),args=["--disable-background-networking","--disable-sync","--no-proxy-server","--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"])
 pg=b.new_page(viewport=dict(width=1440,height=920))
 pg.set_default_timeout(6000)
 errors=[]
 pg.on("pageerror",lambda e:errors.append(e.stack or str(e)))
 pg.goto(url)
 pg.fill("#token:enabled",admin)
 pg.click("#login-form button")
 pg.click('[data-tab="case-queue"].nav-button')
 pg.locator('[data-case-id="'+target+'"] button').first.click()
 evidence=pg.locator(".case-summary li").filter(has_text="该次操作未改变对象状态")
 evidence.locator("summary").click()
 expect(evidence).to_contain_text(anchor)
 expect(evidence.locator("small.mono")).to_have_text("权限判定 validated_write_denied · "+version)
 graph=pg.locator("#case-graph")
 graph.locator("g[role=button]").first.press("Enter")
 expect(graph.locator("div[role=status]")).to_be_visible()
 panel=pg.locator("#case-content details").filter(has_text="并案与拆案复核")
 panel.locator("summary").first.click()
 panel.locator("input").first.fill(source)
 panel.get_by_role("button",name="预览影响").click()
 panel.get_by_role("button",name="确认本次修订").click()
 expect(graph.locator('option[value="manual"]')).to_have_count(1)
 pg.click("#console-language")
 panel=pg.locator("#case-content details").filter(has_text="Review merge or split")
 panel.locator("summary").first.click()
 panel.locator("input").first.fill(source)
 panel.locator("select").first.select_option("split")
 panel.get_by_role("button",name="Preview impact").click()
 panel.get_by_role("button",name="Confirm this revision").click()
 expect(graph.locator('option[value="manual"]')).to_have_count(0)
 pg.click('[data-tab="automation"].nav-button')
 for old,edge in [(False,added),(True,removed)]:
  run=pg.locator(".auto-run").filter(has_text=edge.split(" → ")[0] if not old else removed).first
  if run.get_attribute("open") is None: run.locator("summary").first.click()
  refs=run.locator(".auto-handoffs")
  refs.locator("summary").click()
  expect(refs.locator(":scope > code")).to_have_count(int(old))
  delta=refs.locator('[role="status"]')
  for _ in range(2):
   with pg.expect_response(lambda r:r.url.endswith("/analysis")) as response:
    refs.get_by_role("button",name="Compare current handoffs").click()
   assert response.value.status==200
   expect(delta.locator("code")).to_have_text([("No longer verified " if old else "Added ")+edge])
  expect(refs.locator(":scope > code")).to_have_count(int(old))
  if old:
   expect(refs.locator(":scope > code")).to_have_text(removed)
   expect(delta).to_contain_text("Redemption is unavailable")
 pg.locator("#auto-learning > summary").click()
 replay=pg.locator("#auto-learning details").filter(has=pg.locator("#history-validation"))
 replay.locator("summary").click()
 replay.locator("#history-validation").set_input_files(dict(name="review.json",mimeType="application/json",buffer=validation.encode()))
 with pg.expect_response(lambda r:r.url.endswith("/automation/learning") and r.request.method=="POST") as response:
  replay.get_by_role("button",name="Replay held-out tasks").click()
 report=response.value.json()
 assert report["normal_tasks"]==1 and report["actor_groups"]["script"]["permission_unknown"]==1
 expect(replay.locator("table").last).to_contain_text(report["baselines"][0]["local_day"])
 assert not errors,errors
 b.close()
`, []string{site.URL, f.admin, target.ID, source.ID, added, removed, target.Anchor, risk.Version, string(validation)})
}

// Feed the existing normalized association archive through the control
// service and SQLite projection. Neither the task builder nor the reviewer
// sees the archive labels or case names.
func TestReviewTaskArchivedAssociations(t *testing.T) {
	var cases []struct {
		ID, Variant string
		Sessions    []struct{ ID, Protocol, Source string }
		Links       []struct{ From, To, State string }
	}
	var labels map[string]struct{ Truth string }
	for name, dst := range map[string]any{"input": &cases, "truth": &labels} {
		raw, err := os.ReadFile("../../eval/study/testdata/association-" + name + ".json")
		if err != nil || json.Unmarshal(raw, dst) != nil {
			t.Fatal(err)
		}
	}
	f := newControlFixture(t)
	db := f.server.Store.DB
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	correct, wrong, unknown, unscored := 0, 0, 0, 0
	for _, c := range cases {
		sessions, events, protocol := map[string]string{}, map[string]string{}, map[string]string{}
		signals := map[string][]string{}
		first, last := c.Sessions[0].ID, c.Sessions[len(c.Sessions)-1].ID
		if c.Variant == "reverse" {
			slices.Reverse(c.Sessions)
		}
		for _, s := range c.Sessions {
			protocol[s.ID] = s.Protocol
			id := insertSyntheticSearchEvent(t, f, strings.ReplaceAll(uuid.NewString()+uuid.NewString(), "-", ""))
			events[s.ID] = id
			var session string
			if err := db.QueryRow("SELECT session_id FROM events WHERE id=?", id).Scan(&session); err != nil {
				t.Fatal(err)
			}
			sessions[s.ID] = session
			if s.Protocol == "ssh" {
				exec("UPDATE sessions SET transport='ssh',sensor_id='edge-01-ssh' WHERE id=?", session)
			}
			if s.Protocol != "mcp" {
				signals[s.ID] = []string{job.Offered}
			}
			if s.Source != "" {
				exec("INSERT INTO event_evidence VALUES(?,'edge-01','fixture',?)", id, strings.Repeat(s.Source, 32))
			}
		}
		for _, edge := range c.Links {
			to := protocol[edge.To]
			offered, joined := job.SSHOffered, job.SSHJoined
			if to == "mcp" {
				offered, joined = job.MCPOffered, job.MCPJoined
			}
			dest := ""
			if edge.State != "issued_only" {
				signals[edge.To] = append(signals[edge.To], joined)
				dest = events[edge.To]
			}
			if edge.State == "origin_missing" {
				continue
			}
			signals[edge.From] = append(signals[edge.From], offered)
			exec(`INSERT INTO workflow_handoffs(proof,node_id,destination,policy_scope,origin_event,redeemed_event,expires_at,from_http)
 VALUES(?,'edge-01',?,'site',?,?,?,?) ON CONFLICT(proof) DO NOTHING`, events[edge.From], to, events[edge.From], dest, time.Now().Unix()+600, protocol[edge.From] == "http")
			if c.Variant == "revoked" {
				exec("INSERT INTO workflow_handoff_revocations VALUES(?,?)", events[edge.From], time.Now().Unix())
			}
		}
		for id, event := range events {
			raw, _ := json.Marshal(signals[id])
			target := job.Open
			if protocol[id] == "mcp" {
				target = job.Receipt
			}
			exec("UPDATE events SET target=?,signals=? WHERE id=?", target, string(raw), event)
		}
		if c.Variant == "omit-origin" {
			exec("DELETE FROM events WHERE id=?", events[first])
		}
		if c.Variant == "partial" {
			exec("UPDATE sessions SET steps=steps+1 WHERE id=?", sessions[first])
		}
		review := func(id string) reviewResult {
			t.Helper()
			r, err := f.server.reviewSession(t.Context(), sessions[id], 0, nil, false, "auto", 0, 0)
			if c.Variant == "omit-origin" && id == first && err == errReviewMissing {
				return r
			}
			if err != nil {
				t.Fatal(c.ID, err)
			}
			if (r.Continuity != "unknown" || len(r.TaskGaps) > 0) && r.Focus != "trace_task" {
				t.Fatal(c.ID, r)
			}
			return r
		}
		a, b := review(first), review(last)
		if c.Variant == "partial" && !slices.Contains(b.TaskGaps, "sequence_missing") || c.Variant == "revoked" && !slices.Contains(a.TaskGaps, "handoff_revoked") {
			t.Fatal(c.ID, a, b)
		}
		if len(c.Links) > 1 && c.Links[0].From != c.Links[1].From && c.Links[0].To == c.Links[1].To && (b.Continuity != "conflict" || len(b.Handoffs) > 0) {
			t.Fatal("conflicting parents accepted", c.ID, b)
		}
		got := "unknown"
		if a.Task != "" && b.Task != "" && a.Continuity != "conflict" && b.Continuity != "conflict" {
			got = "separate"
			if a.Task == b.Task {
				got = "linked"
			}
		}
		switch want := labels[c.ID].Truth; {
		case want == "unavailable":
			unscored++
		case got == want:
			correct++
		case got == "unknown":
			unknown++
			if len(b.TaskGaps) == 0 {
				t.Fatal(c.ID, b)
			}
		default:
			wrong++
			t.Errorf("%s got %s want %s", c.ID, got, want)
		}
	}
	if correct != 18 || wrong != 0 || unknown != 6 || unscored != 2 {
		t.Fatal(correct, wrong, unknown, unscored)
	}
}
