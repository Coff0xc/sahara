package control

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/model"
)

func TestAutomationSequenceMaterialAndCutoff(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, _ := io.ReadAll(r.Body)
		s := string(body)
		if !strings.Contains(s, "0:scan") || !strings.Contains(s, "1:anomaly") || strings.Contains(s, "2:scan") || strings.Contains(s, "sql_probe") || strings.Contains(s, "edge-01") {
			t.Errorf("unexpected window at trigger: %s", s)
		}
		content := `{"order":[1,0,2,3],"idea":"shift","path":["0:scan","1:anomaly"],"alternative":"routine","contrast":["0:scan"],"limit":"intent","next":"check_schedule","at":"0:scan"}`
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]string{"content": content}, "finish_reason": "stop"}}})
	}))
	defer provider.Close()
	f := newControlFixtureWithConfig(t, func(c *config.Config) {
		c.ReviewURL, c.ReviewModel = provider.URL+"/rank", "sequence-local"
	})
	rule := reviewRule{Enabled: true, Assist: true, Triggers: []string{"anomaly"}, DailyCap: 1}
	automationRequest(t, f, "PUT", automationURL, f.admin, map[string]any{"config": rule, "confirm": true}, 200)
	first := automationObservation(t, f, f.node, "edge-01-http", "c", model.SignalScanner)
	trigger := automationObservation(t, f, f.node, "edge-01-http", "c", model.SignalSQLProbe)
	automationObservation(t, f, f.node, "edge-01-http", "c", model.SignalScanner)
	if calls.Load() != 0 {
		t.Fatal("called model before review")
	}
	snapshot := automationTick(t, f)
	if len(snapshot.Runs) != 1 || snapshot.Runs[0].Event != trigger {
		t.Fatal("missing automatic review", snapshot.Runs)
	}
	result := snapshot.Runs[0].Result
	if result.Source != "model" || !result.Reserved || result.Analysis == nil || result.Focus != "review_anomaly" || result.Count != 1 || result.Sample != 2 {
		t.Fatalf("lost analysis or changed local evidence: %+v", result)
	}
	path := result.Analysis.Primary.Evidence
	if len(path) != 2 || path[0].Event != first || path[1].Event != trigger || result.Analysis.Alternative.Idea != "routine" || result.Analysis.At != 0 {
		t.Fatal("wrong cited evidence", result.Analysis)
	}
	if again := automationTick(t, f); calls.Load() != 1 || len(again.Runs) != 1 || again.Runs[0].Result.CallID != result.CallID {
		t.Fatal("replayed analysis")
	}
	assertStructuredModelAudit(t, f, 1, 1, 0, "review_rank", "success", "accepted")
}
