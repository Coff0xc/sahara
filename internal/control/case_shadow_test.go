package control

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/casework"
)

// Reuse the already observed, labeled positive and benign case pair. The
// positive case loses supporting evidence during the existing retention test.
func assertShadowSampleAccounting(t *testing.T, f *controlFixture, positive, benign casework.Case, missing bool, positiveUnknown bool) {
	t.Helper()
	samples := []casework.ShadowSample{{CaseID: positive.ID, Expected: "positive"}, {CaseID: benign.ID, Expected: "benign"}}
	path := "/api/v1/case-shadow"
	input := map[string]any{"samples": samples}
	if response := f.request(t, http.MethodPost, path, f.node, input); response.Code != 401 {
		t.Fatalf("node could review the case batch: %d", response.Code)
	}
	response := f.request(t, http.MethodPost, path, f.admin, input)
	if response.Code != 200 || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("shadow batch: HTTP %d %s", response.Code, response.Body.String())
	}
	var out struct {
		Version         string `json:"version"`
		LabelSource     string `json:"label_source"`
		Samples         int    `json:"samples"`
		Positive        int    `json:"declared_positive"`
		Benign          int    `json:"declared_benign"`
		UnknownPositive int    `json:"unknown_positive"`
		UnknownBenign   int    `json:"unknown_benign"`
		MissedPositive  int    `json:"missed_positive"`
		TruePositive    int    `json:"true_positive"`
		TrueNegative    int    `json:"true_negative"`
		FalsePositive   int    `json:"false_positive"`
		FalseNegative   int    `json:"false_negative"`
		Insufficient    int    `json:"insufficient_evidence"`
		Observations    []struct {
			CaseID      string           `json:"case_id"`
			Revision    int              `json:"revision"`
			Expected    string           `json:"expected"`
			State       string           `json:"evidence_state"`
			SnapshotSHA string           `json:"snapshot_sha256"`
			Finding     casework.Finding `json:"finding"`
		} `json:"observations"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.LabelSource != "operator_supplied" || out.Samples != len(samples) || out.Positive != 1 ||
		out.Benign != 1 || out.FalsePositive != 0 || out.FalseNegative != 0 || len(out.Observations) != len(samples) {
		t.Fatalf("batch did not preserve the declared label denominator: %s", response.Body.String())
	}
	wantPositive, wantUnknownPositive, wantNegative, wantUnknownBenign := 1, 0, 1, 0
	if positiveUnknown || missing {
		wantPositive, wantUnknownPositive = 0, 1
	}
	if missing {
		wantNegative, wantUnknownBenign = 0, 1
	}
	if out.TruePositive != wantPositive || out.UnknownPositive != wantUnknownPositive ||
		out.TrueNegative != wantNegative || out.UnknownBenign != wantUnknownBenign ||
		out.Insufficient != wantUnknownPositive+wantUnknownBenign || out.MissedPositive != wantUnknownPositive {
		t.Fatalf("unknown cases were omitted or counted as measured outcomes: %s", response.Body.String())
	}
	for i, observation := range out.Observations {
		if observation.CaseID != samples[i].CaseID || observation.Expected != samples[i].Expected {
			t.Fatalf("shadow changed the registered sample identity: %+v", observation)
		}
		if missing {
			if observation.State != "case_missing" || observation.Revision != 0 || observation.SnapshotSHA != "" ||
				observation.Finding.Result != "insufficient_evidence" {
				t.Fatalf("missing sample fabricated evidence: %+v", observation)
			}
			continue
		}
		current := f.request(t, http.MethodGet, "/api/v1/cases/"+observation.CaseID, f.admin, nil)
		var snapshot casework.Snapshot
		if err := json.Unmarshal(current.Body.Bytes(), &snapshot); current.Code != 200 || err != nil {
			t.Fatalf("independent case snapshot: %d %v", current.Code, err)
		}
		raw, err := canonical.Marshal(snapshot)
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(raw)
		expectedState := "available"
		if i == 0 && positiveUnknown {
			expectedState = "insufficient_evidence"
		}
		if observation.Revision != snapshot.Case.Revision || observation.SnapshotSHA != hex.EncodeToString(digest[:]) ||
			observation.State != expectedState || observation.Finding.Result != snapshot.Findings[0].Result {
			t.Fatalf("shadow sample does not match independently read retained snapshot: %+v", observation)
		}
	}
	t.Logf("actual shadow batch: positive=%d benign=%d true-positive=%d true-negative=%d unknown-positive=%d unknown-benign=%d missed-positive=%d",
		out.Positive, out.Benign, out.TruePositive, out.TrueNegative, out.UnknownPositive, out.UnknownBenign, out.MissedPositive)
}
