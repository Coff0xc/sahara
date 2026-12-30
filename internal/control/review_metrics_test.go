package control

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/siemimport"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

func TestReviewMergeAndPairedAccounting(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		var choices struct {
			Options []json.RawMessage `json:"options"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Messages) != 2 ||
			json.Unmarshal([]byte(request.Messages[1].Content), &choices) != nil || len(choices.Options) == 0 {
			t.Error("invalid normal review fixture request")
			w.WriteHeader(400)
			return
		}
		order := make([]int, len(choices.Options))
		for i := range order {
			order[i] = len(order) - 1 - i
		}
		ranked, _ := json.Marshal(order)
		usage := map[string]any{"prompt_tokens": 2, "completion_tokens": 1, "total_tokens": 3}
		if calls.Add(1) <= 2 {
			usage["cost"], usage["currency"] = 0.25, "USD"
		}
		var window struct{ Sequence []struct{ Refs []string } }
		if json.Unmarshal([]byte(request.Messages[1].Content), &window) != nil || len(window.Sequence) != 1 || len(window.Sequence[0].Refs) == 0 {
			t.Error("invalid sample")
			return
		}
		writeReviewAnalysis(w, string(ranked), window.Sequence[0].Refs[0], usage)
	}))
	defer provider.Close()
	f := newControlFixtureWithConfig(t, func(c *config.Config) {
		c.ReviewURL, c.ReviewModel = provider.URL+"/rank", "review-synthetic"
	})
	cfg := reviewRule{Task: "auto", Enabled: true, Assist: true, Triggers: []string{"visit"}}
	for _, path := range []string{automationURL, automationURL + "?slot=2"} {
		cfg.Merge = path != automationURL
		automationRequest(t, f, "PUT", path, f.admin, map[string]any{"config": cfg, "confirm": true}, 200)
	}
	for _, key := range []string{"a", "b"} {
		insertSyntheticSearchEvent(t, f, strings.Repeat(key, 64))
	}
	var preview struct{ Mergeable int }
	if err := json.Unmarshal(automationRequest(t, f, "PUT", automationURL+"?slot=2", f.admin, map[string]any{"config": cfg, "preview": true}, 200), &preview); err != nil || preview.Mergeable != 2 {
		t.Fatal(preview, err)
	}
	runs := automationTick(t, f).Runs
	organizationRestart(t, f, f.config)
	var second struct {
		Runs  []reviewRun
		Stats reviewStats
	}
	if err := json.Unmarshal(automationRequest(t, f, "GET", automationURL+"?slot=2", f.admin, nil, 200), &second); err != nil || len(runs) != 2 || len(second.Runs) != 0 || len(second.Stats.Skips) != 2 || second.Stats.Skips[0].Reason != "merged #1 v1" {
		t.Fatal(second, err)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected two actual local provider requests, got %d", calls.Load())
	}
	makePairs := func(rows []reviewRun) []taskPair {
		t.Helper()
		pairs := []taskPair{}
		for i, run := range rows {
			if run.Result.Source != "model" || !run.Result.Reserved || run.Result.CallID == "" {
				t.Fatalf("run lacks actual managed model result: %+v", run.Result)
			}
			// Feedback pricing remains a human observation. Deliberately
			// different values must never replace the signed provider cost.
			cost := 99.0
			automationRequest(t, f, "POST", automationURL+"/feedback", f.admin, reviewVote{Slot: 1, Sequence: run.Sequence, Outcome: "adopted", Currency: "EUR", Cost: &cost}, 200)
			pairs = append(pairs, taskPair{run.Sequence, run.Version, i == 0, taskRating{run.Result.Baseline, "accepted", 40000}, taskRating{run.Result.Tasks[0], "accepted", 10000}})
		}
		return pairs
	}
	pairs := makePairs(runs)
	submit := func(code int) timingComparison {
		t.Helper()
		res := automationRequest(t, f, "POST", automationURL+"/compare", f.admin, map[string]any{"slot": 1, "pairs": pairs}, code)
		var got timingComparison
		if code == 200 {
			if err := json.Unmarshal(res, &got); err != nil {
				t.Fatal(err)
			}
		}
		return got
	}
	if got := submit(200); got.PerMinute == nil || *got.PerMinute != 0.5 || got.CostSource != "provider_exchange_receipt" ||
		got.Priced != 2 || len(got.Cost) != 1 || got.Cost["USD"] != 0.5 {
		t.Fatal(got)
	}
	var original []byte
	if err := f.server.Store.DB.QueryRow("SELECT record FROM review_runs WHERE slot=1 AND seq=?", runs[0].Sequence).Scan(&original); err != nil {
		t.Fatal(err)
	}
	mutate := func(run reviewRun) {
		t.Helper()
		raw, err := json.Marshal(run)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.server.Store.DB.Exec("UPDATE review_runs SET record=? WHERE slot=1 AND seq=?", raw, runs[0].Sequence); err != nil {
			t.Fatal(err)
		}
	}
	damaged := runs[0]
	damaged.Result.Focus = "review_alternative"
	if damaged.Result.Focus == runs[0].Result.Focus {
		damaged.Result.Focus = "trace_origin"
	}
	mutate(damaged)
	submit(409)
	damaged = runs[0]
	damaged.Result.CallID = runs[1].Result.CallID
	mutate(damaged)
	submit(409)
	// A historical-format materialized success without a bound call remains
	// readable in the original review list. It establishes no cost benefit.
	damaged.Result.CallID = ""
	mutate(damaged)
	submit(409)
	var retained struct {
		Runs []reviewRun `json:"runs"`
	}
	if err := json.Unmarshal(automationRequest(t, f, "GET", automationURL, f.admin, nil, 200), &retained); err != nil || len(retained.Runs) != 2 {
		t.Fatalf("historical review became unreadable: %v", err)
	}
	if _, err := f.server.Store.DB.Exec("UPDATE review_runs SET record=? WHERE slot=1 AND seq=?", original, runs[0].Sequence); err != nil {
		t.Fatal(err)
	}
	submit(200)
	pairs[1].Model.Decision = "corrected"
	if submit(200).PerMinute != nil {
		t.Fatal("cost credit with more corrections")
	}
	pairs[1] = pairs[0]
	pairs[1].ModelFirst = false
	submit(409)
	for _, key := range []string{"c", "d"} {
		insertSyntheticSearchEvent(t, f, strings.Repeat(key, 64))
	}
	newRuns := automationTick(t, f).Runs
	if len(newRuns) != 4 || calls.Load() != 4 {
		t.Fatalf("normal unpriced provider runs: %d requests %d results", calls.Load(), len(newRuns))
	}
	pairs = makePairs(newRuns[:2])
	if got := submit(200); got.PerMinute != nil || got.Priced != 0 || len(got.Cost) != 0 {
		t.Fatalf("manual feedback turned unknown provider costs into savings: %+v", got)
	}
	beforeFailure := automationStatus(t, f)
	insertSyntheticSearchEvent(t, f, strings.Repeat("f", 64))
	if _, err := f.server.Store.DB.Exec(`CREATE TRIGGER reject_review_material_receipt BEFORE INSERT ON audit
 WHEN NEW.action='review_run_committed' BEGIN SELECT RAISE(ABORT,'fixture receipt failure'); END`); err != nil {
		t.Fatal(err)
	}
	if err := f.server.runReviewRule(t.Context(), beforeFailure.Rule); err == nil {
		t.Fatal("review material committed without its authoritative receipt")
	}
	failed := automationStatus(t, f)
	if failed.Rule.Cursor != beforeFailure.Rule.Cursor || len(failed.Runs) != len(beforeFailure.Runs) || calls.Load() != 5 {
		t.Fatalf("failed receipt changed review cursor or materialized result: %+v calls=%d", failed.Rule, calls.Load())
	}
	audit, err := f.server.Store.AuditPage(t.Context(), store.AuditQuery{Action: "review_run_committed", Limit: 10, ReconcileModelCalls: true})
	if err != nil || !audit.Valid || len(audit.Items) != 4 || audit.ModelCalls.ClosedCalls != 5 {
		t.Fatalf("provider completion and review-material settlement were conflated: %+v %v", audit, err)
	}
	if _, err := f.server.Store.DB.Exec("DROP TRIGGER reject_review_material_receipt"); err != nil {
		t.Fatal(err)
	}
	t.Log("actual loopback model: two signed priced results and two signed unknown-priced results; missing and changed materialized proof rejected")
	t.Log("provider receipt survived failed review-material transaction; no fifth review result or cursor advance was committed")
}

func TestReviewSlotsMigrationAndFeedback(t *testing.T) {
	f := newControlFixture(t)
	db := f.server.Store.DB
	_, err := db.Exec(`CREATE TABLE review_rules(id INTEGER PRIMARY KEY CHECK(id=1),version INTEGER,cursor INTEGER,options BLOB,advisories BLOB);
 CREATE TABLE review_runs(seq INTEGER PRIMARY KEY,session TEXT,trigger TEXT,event TEXT UNIQUE,version INTEGER,created INTEGER,record BLOB);
 INSERT INTO review_rules VALUES(1,7,0,'{"enabled":true,"task":"check_event_gap","triggers":["visit"],"cooldown":60}','[]');`)
	if err != nil {
		t.Fatal(err)
	}
	organizationRestart(t, f, f.config)
	if st := automationStatus(t, f); st.Rule.Version != 7 || !st.Rule.Config.Enabled {
		t.Fatal("legacy config lost", st)
	}
	cfg := reviewRule{Task: "review_automation", Enabled: true, Triggers: []string{"visit"}}
	url := automationURL + "?slot=2"
	save := map[string]any{"config": cfg, "confirm": true, "expected": 0}
	automationRequest(t, f, "PUT", url, f.admin, save, 200)
	automationRequest(t, f, "PUT", url, f.admin, save, 409)
	first := insertSyntheticSearchEvent(t, f, strings.Repeat("a", 64))
	second := insertSyntheticSearchEvent(t, f, strings.Repeat("a", 64))
	primary := automationTick(t, f)
	var preview struct {
		Matched int
		Overlap map[int]int
	}
	if err := json.Unmarshal(automationRequest(t, f, "PUT", url, f.admin, map[string]any{"preview": true, "config": cfg}, 200), &preview); err != nil || preview.Matched != 2 || preview.Overlap[1] != 2 {
		t.Fatal(preview, err)
	}
	if len(primary.Runs) != 1 || primary.Runs[0].Event != first {
		t.Fatal(primary)
	}
	type snapshot struct {
		Runs  []reviewRun `json:"runs"`
		Stats reviewStats `json:"stats"`
	}
	get := func() snapshot {
		var x snapshot
		if err := json.Unmarshal(automationRequest(t, f, "GET", url, f.admin, nil, 200), &x); err != nil {
			t.Fatal(err)
		}
		return x
	}
	other := get()
	if len(other.Runs) != 2 || other.Runs[0].Event != second || other.Runs[1].Event != first {
		t.Fatal("rule cooldown leaked", other)
	}
	vote := reviewVote{Slot: 2, Sequence: other.Runs[0].Sequence, Outcome: "corrected", Seconds: 72}
	automationRequest(t, f, "POST", automationURL+"/feedback", f.admin, vote, 200)
	automationRequest(t, f, "POST", automationURL+"/feedback", f.admin, vote, 409)
	organizationRestart(t, f, f.config)
	if v := get().Stats.Feedback[vote.Sequence]; v != vote {
		t.Fatal("feedback lost", v)
	}
	if s, err := f.server.reviewStats(t.Context(), primary.Rule); err != nil || len(s.Skips) != 1 || s.Skips[0].Event != second || len(s.Feedback) != 0 {
		t.Fatal(s, err)
	}
	for i, slot := range []int{2, 2, 1} {
		allowed, err := f.server.managementStore().ReserveReviewModelCallBudget(t.Context(), slot, 1, reviewLimit, uuid.NewString(), "local-test", "review_rank")
		if err != nil || allowed != (i != 1) {
			t.Fatal("slot budget", slot, allowed, err)
		}
	}
}

func TestIntelTrialRequiresLiveReceiptsAndDifferentReviewer(t *testing.T) {
	f := newControlFixture(t)
	analyst := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Analyst))
	src := externalBase + "/import?source=" + obsSource + "&authorization=" + obsAuth + "&approved=true"
	batch := siemimport.Batch{Version: 1, Source: obsSource, Authorization: obsAuth, First: 1, Through: 3, Events: []siemimport.Event{
		{ID: obsEvent, Sequence: 1, Observed: time.Now(), Protocol: "http", Outcome: "unknown"},
		{ID: obsEvent2, Sequence: 3, Observed: time.Now(), Protocol: "ssh", Outcome: "success"},
	}}
	var preview struct{ Unknown, Gaps int }
	if err := json.Unmarshal(automationRequest(t, f, "POST", src+"&preview=true", f.admin, batch, 200), &preview); err != nil || preview.Unknown != 1 || preview.Gaps != 1 {
		t.Fatal(preview, err)
	}
	if ok, _ := siemimport.Exists(f.server.externalDirectory()); ok {
		t.Fatal("preview wrote external ledger")
	}
	automationRequest(t, f, "POST", src, f.admin, batch, 201)
	url := externalBase + "/intelligence"
	draft := map[string]any{"action": "trial", "scope": "operations", "days": 7, "refs": []intelRef{{obsSource, obsEvent, false}, {obsSource, obsEvent2, true}}}
	var x intelReview
	if err := json.Unmarshal(automationRequest(t, f, "POST", url, f.admin, draft, 200), &x); err != nil || x.Packet.Support != 1 || len(x.Packet.Evidence) != 2 {
		t.Fatal(x, err)
	}
	export := url + "?id=" + x.Packet.ID + "&export=true"
	c := queueCase(t, f)
	ref, err := siemimport.Lookup(t.Context(), f.server.externalDirectory(), obsSource, obsEvent)
	if err != nil {
		t.Fatal(err)
	}
	link := store.SourceDecision{Operation: uuid.NewString(), Revision: c.Revision, Action: "associate", Event: c.Anchor, Kind: "external_observation", Source: obsSource, Record: obsEvent, Digest: ref.Receipt.SHA256}
	path := "/api/v1/cases/" + c.ID + "/sources"
	automationRequest(t, f, "POST", path, analyst, link, 201)
	checkRefs := func(n int) {
		var history struct {
			IDs []string `json:"related_cases"`
		}
		if err := json.Unmarshal(automationRequest(t, f, "GET", url+"?id="+x.Packet.ID, analyst, nil, 200), &history); err != nil || len(history.IDs) != n || (n > 0 && history.IDs[0] != c.ID) {
			t.Fatal(history, err)
		}
	}
	checkRefs(1)
	automationRequest(t, f, "POST", path, analyst, store.SourceDecision{Operation: uuid.NewString(), Revision: c.Revision, Action: "withdraw", Withdraws: link.Operation}, 201)
	checkRefs(0)
	review := map[string]any{"action": "approve", "expected": 1, "id": x.Packet.ID}
	automationRequest(t, f, "GET", export, f.admin, nil, 409)
	automationRequest(t, f, "POST", url, f.admin, review, 409)
	automationRequest(t, f, "POST", url, analyst, review, 200)
	packet := string(automationRequest(t, f, "GET", export, f.admin, nil, 200))
	for _, private := range []string{obsEvent, obsSource, obsAuth, obsEvent2} {
		if strings.Contains(packet, private) {
			t.Fatal("export includes local reference")
		}
	}
	cfg := reviewRule{Enabled: true, Task: "auto", Triggers: []string{"visit"}, Packet: x.Packet.ID, PacketVersion: 2}
	automationRequest(t, f, "PUT", automationURL, f.admin, map[string]any{"config": cfg, "confirm": true}, 200)
	now := time.Now().UnixMilli()
	b := receiverBatch{Packet: x.Packet.ID, Version: 2, Receiver: strings.Repeat("a", 64), Authorization: strings.Repeat("b", 64), AsOf: now, Deadlines: map[string]int64{"received": 100, "queryable": 200, "ticket": 300, "signed": 400}, Records: []receiverRecord{{Event: c.Anchor, Stage: "sent", Time: now, Proof: strings.Repeat("4", 64)}}}
	var receipt receiverReport
	if err := json.Unmarshal(automationRequest(t, f, "POST", externalBase+"/reconcile", f.admin, b, 200), &receipt); err != nil || receipt.MatchedLocal != 1 {
		t.Fatal(receipt, err)
	}
	review["action"] = "withdraw"
	automationRequest(t, f, "POST", url, f.admin, review, 409)
	review["expected"] = 2
	automationRequest(t, f, "POST", url, f.admin, review, 200)
	var withdrawn intelPacket
	if err := json.Unmarshal(automationRequest(t, f, "GET", export, f.admin, nil, 200), &withdrawn); err != nil || withdrawn.Status != "withdrawn" || withdrawn.Previous != 2 || withdrawn.Version != 3 {
		t.Fatal(withdrawn, err)
	}
	var history struct {
		Dependencies []struct {
			Kind          string
			PacketVersion int `json:"packet_version"`
		}
	}
	if err := json.Unmarshal(automationRequest(t, f, "GET", url+"?id="+x.Packet.ID, f.admin, nil, 200), &history); err != nil || len(history.Dependencies) != 2 || history.Dependencies[0].Kind != "receipt" || history.Dependencies[1].PacketVersion != 2 {
		t.Fatal(history, err)
	}
	automationRequest(t, f, "PUT", automationURL, f.admin, map[string]any{"config": cfg, "expected": 1, "confirm": true}, 409)
}

func TestLiveLoadAndForecastBacktest(t *testing.T) {
	f := newControlFixture(t)
	ctx := t.Context()
	now := time.Now().Add(time.Minute)
	insertSyntheticSearchEvent(t, f, strings.Repeat("b", 64))
	f.server.flow.reading.Add(1)
	insertSyntheticSearchEvent(t, f, strings.Repeat("a", 64))
	f.server.flow.reading.Add(-1)
	f.server.flow.record(ingressReceipt{state: refusedIngress, capacity: true}, true, false, 30*time.Millisecond)
	if err := f.server.sampleCapacity(ctx, now); err != nil {
		t.Fatal(err)
	}
	trend, err := f.server.capacityHistory(ctx, now)
	if err != nil || trend.Flow == nil || trend.Flow.New != 2 || trend.Flow.Concurrent != 1 || trend.Flow.Cohorts["late"].P95 != 30000 || trend.Flow.Cohorts["late"].Capacity != 1 {
		t.Fatal("incorrect visible cohorts", err, trend.Flow)
	}
	quality := func(total int, offline int) forecastQuality {
		x := capacityTrend{Capacity: 20}
		for i := 0; i <= 20; i++ {
			p := capacityPoint{At: now.Unix() + int64(60*i), Retained: i}
			if i == 20 {
				p.Retained = total
			}
			if i == 18 {
				p.Offline = offline
			}
			x.Points = append(x.Points, p)
		}
		x.backtest()
		return x.Quality
	}
	if hit := quality(20, 0); hit.Hits != 1 || hit.Lead != 300 || hit.MAE != 0 {
		t.Fatal(hit)
	}
	if wrong := quality(19, 0); wrong.False != 1 || wrong.MAE != 1 {
		t.Fatal(wrong)
	}
	if quality(20, 1).Count != 0 {
		t.Fatal("outage scored as continuous")
	}
}

func TestForecastNeedsRecentWindowsAndAccountsForCatchUp(t *testing.T) {
	f := newControlFixture(t)
	ctx := t.Context()
	start := time.Now().Truncate(time.Minute)
	for i := 0; i <= 15; i++ {
		if i%5 == 0 {
			insertSyntheticSearchEvent(t, f, strings.Repeat("a", 64))
		}
		if err := f.server.sampleCapacity(ctx, start.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	now := start.Add(15 * time.Minute)
	trend, err := f.server.capacityHistory(ctx, now)
	if err != nil || trend.Windows != 3 || len(trend.Hours) != 3 || trend.NetRates[1] != 12 || trend.Hours[1] == nil {
		t.Fatal(trend, err)
	}
	before := *trend.Hours[1]
	backlog := capacityTrend{Capacity: trend.Capacity, Points: trend.Points}
	backlog.Points[15].Pending = 12
	backlog.forecast(now)
	if *backlog.Hours[1] != before-1 || backlog.BacklogChange != 12 {
		t.Fatal(backlog)
	}
	stale, err := f.server.capacityHistory(ctx, now.Add(2*time.Minute))
	if err != nil || !stale.Stale || len(stale.Hours) > 0 {
		t.Fatal("stale data forecast", stale, err)
	}
}
