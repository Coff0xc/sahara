package control

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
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
	original := request(http.MethodGet, path+"/history", f.admin, nil, 200, nil)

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
	firstReceipt := request(http.MethodPost, path+"/reviews", f.admin, first, 200, &reviewed)
	request(http.MethodPost, path+"/reviews", f.admin, first, 200, &retry)
	if !reflect.DeepEqual(reviewed, retry) || reviewed.Revision != 1 || reviewed.Result.Classification != "known_advisory_candidate" ||
		reviewed.Publication != "observed_before_publication" || reviewed.FirstObserved != testObserved.UnixMilli() ||
		reviewed.Provenance.SourceRef != first.Catalog.SourceRef || !reviewed.Provenance.Published.Equal(published) ||
		len(reviewed.Evidence) != 1 || reviewed.Evidence[0].Retention != "retained_event" || reviewed.Evidence[0].Excerpt != "retained_sealed" {
		t.Fatalf("reevaluation lost provenance: %+v", reviewed)
	}
	candidate := request(http.MethodGet, path+"/history", f.admin, nil, 200, nil)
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
	retractedReceipt := request(http.MethodPost, path+"/reviews", f.admin, retract, 200, &retracted)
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
	correctedReceipt := request(http.MethodPost, path+"/reviews", f.admin,
		casework.AdvisoryReviewInput{Operation: uuid.NewString(), Expected: new(2), Action: "reevaluate", Catalog: &corrected}, 200, &later)
	if later.Result.Classification != "unclassified" || later.Result.Candidates[0].Reason != "version_not_listed" ||
		later.Evidence[0].Retention != "derived_only" || later.Publication != "observed_before_publication" {
		t.Fatalf("corrected catalog did not preserve known history: %+v", later)
	}
	correctedHistory := request(http.MethodGet, path+"/history", f.admin, nil, 200, &history)
	if history.Current.ID != later.ID || history.Current.Classification != "unclassified" ||
		history.Retractions[reviewed.ID] != retracted.ID || len(history.Reviews) != 3 {
		t.Fatalf("updated catalog revived the wrong historical candidate: %+v", history)
	}
	if valid, err := f.server.Store.VerifyAudit(ctx); err != nil || !valid {
		t.Fatalf("advisory audit chain: %t %v", valid, err)
	}
	audit := verifyAdvisoryAuditReceipts(t, f, record.ID, initial.Sample.ID, map[string]string{
		reviewed.ID: firstReceipt, retracted.ID: retractedReceipt, later.ID: correctedReceipt,
	})
	if directory := os.Getenv("SAHARA_TEST_ADVISORY_CAPTURE_DIR"); directory != "" {
		t.Cleanup(func() {
			if !t.Failed() {
				captureAdvisoryReview(t, directory, advisoryReviewCapture{
					Original: json.RawMessage(original), Candidate: json.RawMessage(candidate),
					Retracted: json.RawMessage(raw), Corrected: json.RawMessage(correctedHistory), Audit: audit,
				})
			}
		})
	}
}

func TestCaseAdvisoryHistoryRejectsCorruptReviewReceipts(t *testing.T) {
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
		"synthetic-review-receipt-check", "", event, observation.SensorID, nil)
	if err != nil {
		t.Fatal(err)
	}
	assert := func(method, path, token string, input any, status int, target any) {
		t.Helper()
		response := f.request(t, method, path, token, input)
		if response.Code != status {
			t.Fatalf("%s: HTTP %d, expected %d: %s", method, response.Code, status, response.Body.String())
		}
		if status == 409 && !strings.Contains(response.Body.String(), `"code":"advisory_history_unverified"`) {
			t.Fatalf("%s did not report evidence integrity conflict: %s", method, response.Body.String())
		}
		if target != nil {
			if err := json.Unmarshal(response.Body.Bytes(), target); err != nil {
				t.Fatal(err)
			}
		}
	}
	assert(http.MethodPost, "/internal/v1/interact", f.node, observation, 200, nil)
	const base = "/api/v1/cases"
	var record casework.Case
	assert(http.MethodPost, base, f.admin, map[string]string{"event_id": event.String()}, 200, &record)
	samples := base + "/" + record.ID + "/advisories"
	fact := casework.InventoryFact{Product: "synthetic/approval", Version: "4.2", Behavior: "read_only"}
	var initial struct {
		Sample casework.AdvisoryGroup `json:"sample"`
	}
	assert(http.MethodPost, samples, f.admin, map[string]any{"event_id": event.String(),
		"inventory": casework.AdvisoryInput{CatalogVersion: "exercise-1", Fact: fact}}, 200, &initial)
	path := samples + "/" + initial.Sample.ID
	input := casework.AdvisoryReviewInput{Operation: uuid.NewString(), Expected: new(0), Action: "reevaluate",
		Catalog: &casework.AdvisoryCatalog{Source: "vendor", SourceRef: "synthetic-feed", Version: "exercise-2",
			Published: time.Now().Add(-time.Hour), Advisories: []casework.Advisory{{
				ID: "CVE-2099-4242", Product: fact.Product, Versions: []string{"4.2"}, Behavior: "read_only"}}}}
	var valid casework.AdvisoryReview
	assert(http.MethodPost, path+"/reviews", f.admin, input, 200, &valid)
	assert(http.MethodGet, path+"/history", f.admin, nil, 200, nil)
	mutate := func(query string, args ...any) {
		t.Helper()
		if _, err := f.server.Store.DB.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	var original, fingerprint, round string
	if err := f.server.Store.DB.QueryRowContext(ctx, `SELECT receipt,request_sha256,round_id
 FROM investigation_case_advisory_reviews WHERE case_id=? AND sample_id=? AND operation_id=?`,
		record.ID, initial.Sample.ID, input.Operation).Scan(&original, &fingerprint, &round); err != nil {
		t.Fatal(err)
	}
	if verified, err := f.server.Store.VerifyAudit(ctx); err != nil || !verified {
		t.Fatalf("initial audit: %t %v", verified, err)
	}
	// Simulate damage to a private, synthetic materialized receipt while
	// retaining its independently authenticated audit record.
	valid.Result.Classification = "unclassified"
	damaged, err := json.Marshal(valid)
	if err != nil {
		t.Fatal(err)
	}
	const update = `UPDATE investigation_case_advisory_reviews SET receipt=? WHERE case_id=? AND sample_id=? AND operation_id=?`
	mutate(update, string(damaged), record.ID, initial.Sample.ID, input.Operation)
	assert(http.MethodGet, path+"/history", f.admin, nil, 409, nil)
	assert(http.MethodPost, path+"/reviews", f.admin, input, 409, nil)
	next := casework.AdvisoryReviewInput{Operation: uuid.NewString(), Expected: new(1), Action: "retract", Target: input.Operation, Reason: "analyst_correction"}
	assert(http.MethodPost, path+"/reviews", f.admin, next, 409, nil)
	mutate(update, original, record.ID, initial.Sample.ID, input.Operation)
	assert(http.MethodGet, path+"/history", f.admin, nil, 200, nil)

	mutate(`UPDATE investigation_case_advisory_reviews SET request_sha256=? WHERE case_id=? AND sample_id=? AND operation_id=?`,
		strings.Repeat("1", 64), record.ID, initial.Sample.ID, input.Operation)
	assert(http.MethodGet, path+"/history", f.admin, nil, 409, nil)
	mutate(`UPDATE investigation_case_advisory_reviews SET request_sha256=? WHERE case_id=? AND sample_id=? AND operation_id=?`,
		fingerprint, record.ID, initial.Sample.ID, input.Operation)
	mutate(`UPDATE investigation_case_advisory_reviews SET round_id=? WHERE case_id=? AND sample_id=? AND operation_id=?`,
		strings.Repeat("2", 64), record.ID, initial.Sample.ID, input.Operation)
	assert(http.MethodGet, path+"/history", f.admin, nil, 409, nil)
	mutate(`UPDATE investigation_case_advisory_reviews SET round_id=? WHERE case_id=? AND sample_id=? AND operation_id=?`,
		round, record.ID, initial.Sample.ID, input.Operation)
	mutate(`DELETE FROM investigation_case_advisory_reviews WHERE case_id=? AND sample_id=? AND operation_id=?`,
		record.ID, initial.Sample.ID, input.Operation)
	assert(http.MethodGet, path+"/history", f.admin, nil, 409, nil)
	assert(http.MethodPost, path+"/reviews", f.admin, input, 409, nil)
	mutate(`INSERT INTO investigation_case_advisory_reviews(case_id,sample_id,operation_id,revision,request_sha256,round_id,receipt)
 VALUES(?,?,?,?,?,?,?)`, record.ID, initial.Sample.ID, input.Operation, 1, fingerprint, round, original)
	assert(http.MethodPost, path+"/reviews", f.admin, input, 200, nil)
	assert(http.MethodPost, path+"/reviews", f.admin, next, 200, nil)
	// Load a legitimately authenticated historical receipt using its
	// previous audit format, which recorded only the receipt digest.
	if err := f.server.Store.Write(ctx, func(tx *sql.Tx) error {
		var raw string
		if err := tx.QueryRowContext(ctx, `SELECT detail FROM audit WHERE action='case_advisory_retract'
 AND json_extract(detail,'$.operation_id')=? AND id=(SELECT MAX(id) FROM audit)`, next.Operation).Scan(&raw); err != nil {
			return err
		}
		var detail map[string]any
		decoder := json.NewDecoder(strings.NewReader(raw))
		decoder.UseNumber()
		if err := decoder.Decode(&detail); err != nil {
			return err
		}
		delete(detail, "request_sha256")
		delete(detail, "round_id")
		if _, err := tx.ExecContext(ctx, "DELETE FROM audit WHERE id=(SELECT MAX(id) FROM audit)"); err != nil {
			return err
		}
		return f.server.Store.Audit(ctx, tx, "case_advisory_retract", detail)
	}); err != nil {
		t.Fatal(err)
	}
	var history casework.AdvisoryHistory
	assert(http.MethodGet, path+"/history", f.admin, nil, 200, &history)
	if history.Revision != 2 || history.Current.Classification != "retracted" {
		t.Fatalf("restored and reviewed history: %+v", history)
	}
	assert(http.MethodPost, path+"/reviews", f.admin, next, 200, nil)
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

type advisoryReviewCapture struct {
	Original  json.RawMessage      `json:"original"`
	Candidate json.RawMessage      `json:"candidate"`
	Retracted json.RawMessage      `json:"after_retention_and_retraction"`
	Corrected json.RawMessage      `json:"corrected"`
	Audit     advisoryAuditCapture `json:"audit"`
}

type advisoryAuditCapture struct {
	Valid    bool                   `json:"valid"`
	Receipts []advisoryAuditReceipt `json:"receipts"`
}

type advisoryAuditReceipt struct {
	Case          string `json:"case_id"`
	Sample        string `json:"sample_id"`
	Operation     string `json:"operation_id"`
	Revision      int    `json:"revision"`
	Action        string `json:"action"`
	ReceiptDigest string `json:"receipt_sha256"`
}

func verifyAdvisoryAuditReceipts(t *testing.T, f *controlFixture, caseID, sample string, receipts map[string]string) advisoryAuditCapture {
	t.Helper()
	response := f.request(t, http.MethodGet, "/api/v1/audit", f.admin, nil)
	var result struct {
		Valid bool `json:"valid"`
		Items []struct {
			Action string `json:"action"`
			Detail string `json:"detail"`
		} `json:"items"`
	}
	err := json.Unmarshal(response.Body.Bytes(), &result)
	if response.Code != 200 || err != nil || !result.Valid {
		t.Fatalf("audit API did not verify the chain: HTTP %d (%v)", response.Code, err)
	}
	capture := advisoryAuditCapture{Valid: result.Valid}
	for _, item := range result.Items {
		if item.Action != "case_advisory_reevaluate" && item.Action != "case_advisory_retract" {
			continue
		}
		var row advisoryAuditReceipt
		if err := json.Unmarshal([]byte(item.Detail), &row); err != nil {
			t.Fatal(err)
		}
		if row.Case != caseID || row.Sample != sample {
			continue
		}
		raw, ok := receipts[row.Operation]
		digest := sha256.Sum256([]byte(strings.TrimSpace(raw)))
		if !ok || row.ReceiptDigest != hex.EncodeToString(digest[:]) {
			t.Fatalf("audit does not bind API receipt for %s", row.Operation)
		}
		delete(receipts, row.Operation)
		row.Action = item.Action
		capture.Receipts = append(capture.Receipts, row)
	}
	if len(receipts) != 0 {
		t.Fatal("review receipt missing from the verified audit chain")
	}
	return capture
}

func captureAdvisoryReview(t *testing.T, directory string, capture advisoryReviewCapture) {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatalf("read advisory capture directory: %v", err)
	}
	if len(entries) != 0 {
		t.Fatal("advisory capture requires an empty directory")
	}
	body, err := json.MarshalIndent(capture, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"192.0.2.14", "synthetic-advisory-source-excerpt", "peer_ref", "Authorization", "token_hash"} {
		if strings.Contains(string(body), private) {
			t.Fatal("advisory capture contained private source data")
		}
	}
	path := filepath.Join(directory, "advisory-review.json")
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := file.Write(append(body, '\n'))
	if err := errors.Join(writeErr, file.Close()); err != nil {
		t.Fatal(errors.Join(err, os.Remove(path)))
	}
}
