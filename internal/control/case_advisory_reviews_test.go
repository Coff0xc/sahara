package control

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/google/uuid"
)

func TestCaseAdvisoryReevaluationPreservesHistoryAndRetraction(t *testing.T) {
	f := newControlFixture(t)
	ctx := t.Context()
	node, ok, err := f.server.Registry.Authenticate(ctx, f.node)
	if err != nil || !ok {
		t.Fatalf("fixture node: %t %v", ok, err)
	}
	event := uuid.New()
	observation := model.Observation{EventID: event, SensorID: node.ID + "-http", Transport: "http",
		SessionKey: strings.Repeat("a", 64), PeerRef: strings.Repeat("b", 24), Target: "config",
		Method: "GET", Respond: true}
	observation.Evidence, err = evidence.Capture(node.EvidenceKey, "192.0.2.14", "http",
		"synthetic-advisory-source-excerpt", "", event, observation.SensorID, nil)
	if err != nil {
		t.Fatal(err)
	}
	received := f.request(t, http.MethodPost, "/internal/v1/interact", f.node, observation)
	if received.Code != 200 {
		t.Fatalf("fixture observation failed: %d %s", received.Code, received.Body.String())
	}
	testObserved := time.Date(2024, 12, 28, 10, 0, 0, 0, time.UTC)
	if _, err := f.server.Store.DB.ExecContext(ctx, "UPDATE events SET created=? WHERE id=?", model.Epoch(testObserved), event.String()); err != nil {
		t.Fatal(err)
	}
	request := func(method, path, token string, input any, status int, target any) string {
		t.Helper()
		response := f.request(t, method, path, token, input)
		if response.Code != status {
			t.Fatalf("%s %s: HTTP %d, expected %d: %s", method, path, response.Code, status, response.Body.String())
		}
		if status == 200 && response.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("cacheable advisory history: %s", path)
		}
		if target != nil {
			if err := json.Unmarshal(response.Body.Bytes(), target); err != nil {
				t.Fatal(err)
			}
		}
		return response.Body.String()
	}
	const base = "/api/v1/cases"
	var record casework.Case
	request(http.MethodPost, base, f.admin, map[string]string{"event_id": event.String()}, 200, &record)
	samples := base + "/" + record.ID + "/advisories"
	fact := casework.InventoryFact{Product: "synthetic/approval", Version: "4.2", Behavior: "read_only"}
	var initial struct {
		Sample casework.AdvisoryGroup `json:"sample"`
	}
	request(http.MethodPost, samples, f.admin, map[string]any{"event_id": event.String(),
		"inventory": casework.AdvisoryInput{CatalogVersion: "exercise-1", Fact: fact}}, 200, &initial)
	if initial.Sample.Result.Classification != "unclassified" {
		t.Fatalf("unexpected original classification: %+v", initial.Sample.Result)
	}
	path := samples + "/" + initial.Sample.ID
	request(http.MethodGet, path+"/history", f.node, nil, 401, nil)
	request(http.MethodGet, samples+"/"+strings.Repeat("a", 64)+"/history", f.admin, nil, 404, nil)

	published := time.Date(2025, 2, 3, 10, 0, 0, 0, time.FixedZone("catalog-author", 5*60*60))
	first := casework.AdvisoryReviewInput{Operation: uuid.NewString(), Expected: new(0), Action: "reevaluate", Catalog: &casework.AdvisoryCatalog{
		Source: "vendor", SourceRef: "synthetic-publisher:release-note", Version: "exercise-2", Published: published,
		Advisories: []casework.Advisory{{ID: "CVE-2099-4242", Product: fact.Product, Versions: []string{"4.1", "4.2"}, Behavior: "read_only"}},
	}}
	request(http.MethodPost, path+"/reviews", f.node, first, 401, nil)
	missingRevision := first
	missingRevision.Expected = nil
	request(http.MethodPost, path+"/reviews", f.admin, missingRevision, 422, nil)
	var reviewed, retry casework.AdvisoryReview
	request(http.MethodPost, path+"/reviews", f.admin, first, 200, &reviewed)
	request(http.MethodPost, path+"/reviews", f.admin, first, 200, &retry)
	if !reflect.DeepEqual(reviewed, retry) || reviewed.Revision != 1 || reviewed.Result.Classification != "known_advisory_candidate" ||
		reviewed.Publication != "observed_before_publication" || reviewed.FirstObserved != testObserved.UnixMilli() ||
		reviewed.Provenance.SourceRef != first.Catalog.SourceRef || !reviewed.Provenance.Published.Equal(published) ||
		len(reviewed.Evidence) != 1 || reviewed.Evidence[0].Retention != "retained_event" || reviewed.Evidence[0].Excerpt != "retained_sealed" {
		t.Fatalf("reevaluation lost provenance: %+v", reviewed)
	}
	duplicateCatalog := *first.Catalog
	duplicateCatalog.Advisories = []casework.Advisory{
		{ID: "CVE-2099-4242", Product: fact.Product, Versions: []string{"4.2", "4.1"}, Behavior: "read_only"},
	}
	duplicate := first
	duplicate.Operation, duplicate.Expected, duplicate.Catalog = uuid.NewString(), new(1), &duplicateCatalog
	request(http.MethodPost, path+"/reviews", f.admin, duplicate, 409, nil)
	conflicting := *first.Catalog
	conflicting.Version = "changed-request"
	first.Catalog = &conflicting
	request(http.MethodPost, path+"/reviews", f.admin, first, 409, nil)
	future := conflicting
	future.Published = time.Now().Add(24 * time.Hour)
	request(http.MethodPost, path+"/reviews", f.admin,
		casework.AdvisoryReviewInput{Operation: uuid.NewString(), Expected: new(1), Action: "reevaluate", Catalog: &future}, 422, nil)
	request(http.MethodPost, path+"/reviews", f.admin,
		casework.AdvisoryReviewInput{Operation: uuid.NewString(), Expected: new(1), Action: "retract", Target: initial.Sample.ID, Reason: "analyst_correction"}, 409, nil)

	if pruned, err := f.server.Store.Prune(ctx, 7); err != nil || pruned != 1 {
		t.Fatalf("prune: %d %v", pruned, err)
	}
	retract := casework.AdvisoryReviewInput{Operation: uuid.NewString(), Expected: new(1), Action: "retract", Target: reviewed.ID, Reason: "analyst_correction"}
	var retracted casework.AdvisoryReview
	request(http.MethodPost, path+"/reviews", f.admin, retract, 200, &retracted)
	if retracted.Revision != 2 || retracted.Target != reviewed.ID || len(retracted.Evidence) != 1 ||
		retracted.Evidence[0].Retention != "derived_only" || retracted.Evidence[0].Observed != testObserved.UnixMilli() ||
		retracted.Evidence[0].Excerpt != "unavailable" {
		t.Fatalf("retraction lost receipt or exposed unavailable evidence: %+v", retracted)
	}
	var history casework.AdvisoryHistory
	raw := request(http.MethodGet, path+"/history", f.admin, nil, 200, &history)
	if err := checkRetractionHistory(history, initial.Sample, reviewed, retracted); err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"192.0.2.14", "synthetic-advisory-source-excerpt", "peer_ref"} {
		if strings.Contains(raw, private) {
			t.Fatal("advisory export contained private source data")
		}
	}
	corrected := conflicting
	corrected.Version = "exercise-3"
	corrected.Advisories = []casework.Advisory{
		{ID: "CVE-2099-4242", Product: fact.Product, Versions: []string{"4.1"}, Behavior: "read_only"},
	}
	var later casework.AdvisoryReview
	request(http.MethodPost, path+"/reviews", f.admin,
		casework.AdvisoryReviewInput{Operation: uuid.NewString(), Expected: new(2), Action: "reevaluate", Catalog: &corrected}, 200, &later)
	if later.Result.Classification != "unclassified" || later.Result.Candidates[0].Reason != "version_not_listed" ||
		later.Evidence[0].Retention != "derived_only" || later.Publication != "observed_before_publication" {
		t.Fatalf("corrected catalog did not preserve known history: %+v", later)
	}
	request(http.MethodGet, path+"/history", f.admin, nil, 200, &history)
	if history.Current.ID != later.ID || history.Current.Classification != "unclassified" ||
		history.Retractions[reviewed.ID] != retracted.ID || len(history.Reviews) != 3 {
		t.Fatalf("updated catalog revived the wrong historical candidate: %+v", history)
	}
	if valid, err := f.server.Store.VerifyAudit(ctx); err != nil || !valid {
		t.Fatalf("advisory audit chain: %t %v", valid, err)
	}
}

func checkRetractionHistory(history casework.AdvisoryHistory, original casework.AdvisoryGroup, first, retracted casework.AdvisoryReview) error {
	if !reflect.DeepEqual(history.Original, original) || history.Revision != 2 || len(history.Reviews) != 2 ||
		history.Current != (casework.AdvisoryConclusion{ID: first.ID, Classification: "retracted", RetractedBy: retracted.ID}) ||
		history.Retractions[first.ID] != retracted.ID ||
		!reflect.DeepEqual(history.Reviews[0], first) || !reflect.DeepEqual(history.Evidence, retracted.Evidence) {
		return fmt.Errorf("history did not retain original/reviewed/retracted states: %+v", history)
	}
	return nil
}
