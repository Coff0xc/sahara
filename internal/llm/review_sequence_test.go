package llm

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const sequenceAnswer = `{"order":[1,0,2,3],"idea":"reuse","path":["0:scan","2:followup","3:denial"],"alternative":"separate","contrast":["1:tool","2:followup"],"limit":"outcome","next":"inspect_decision","at":"3:denial"}`

func TestReviewSequenceChecksLocalCitations(t *testing.T) {
	events := []ReviewEvent{
		{"private-a", 1700000000, []string{"scanner", "raw-input"}},
		{"private-b", 1700000001, []string{"agent_trace", "agent_header_artex"}},
		{"private-c", 1700000500, []string{"semantic_followup"}},
		{"private-d", 1700000505, []string{"job_denied"}},
	}
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body := string(raw)
		for _, s := range []string{"private-", "1700000", "raw-input", "agent_trace", "agent_header_artex", "semantic_followup", "job_denied", "499"} {
			if strings.Contains(body, s) {
				t.Errorf("leaked %q", s)
			}
		}
		for _, s := range []string{"0:scan", "1:tool", "2:followup", "3:denial"} {
			if strings.Count(body, s) != 1 {
				t.Errorf("missing or repeated %s", s)
			}
		}
		content := sequenceAnswer
		if r.URL.Path == "/invalid" {
			content = strings.Replace(content, "3:denial", "1:denial", 1)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]string{"content": content}, "finish_reason": "stop"}}})
	}))
	defer provider.Close()
	run := func(path string) ActivityReview {
		got, err := ReviewActivity(t.Context(), events, "http", nil, AdviceConfig{Endpoint: provider.URL + path, Model: "local", Timeout: time.Second})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	got := run("/valid")
	if got.Analysis == nil || got.Source != "model" || got.Tasks[0] != "review_anomaly" {
		t.Fatal(got)
	}
	p := got.Analysis.Primary.Evidence
	if len(p) != 3 || p[1].Event != "private-c" || p[1].Gap != "long" || p[2].Gap != "under1m" || got.Analysis.At != 3 {
		t.Fatal(got.Analysis)
	}
	if failed := run("/invalid"); failed.Analysis != nil || failed.Source != "deterministic" || failed.Reason != "invalid_response" || failed.Tasks[0] != failed.Baseline {
		t.Fatal(failed)
	}
}

func TestReviewSequenceRejectsUngroundedClaims(t *testing.T) {
	var w reviewWindow
	for i, s := range []string{"scanner", "agent_trace", "semantic_followup", "job_denied"} {
		w.append(ReviewEvent{"local", []float64{1, 2, 302, 303}[i], []string{s}})
	}
	if _, a := w.interpret([]byte(sequenceAnswer), false); a == nil {
		t.Fatal("valid pair rejected")
	}
	for old, bad := range map[string]string{
		"0:scan": "0:tool", "2:followup": "0:scan", "1:tool": "99:tool", "3:denial": "-1:denial",
		"reuse": "repeat", "separate": "cadence", "outcome": "clock", "inspect_decision": "check_history",
		`"at":"3:denial"`: `"at":"0:scan"`, `"idea"`: `"IDEA"`, `"order"`: `"command":"ignored","order"`,
		`"limit"`: `"limit":"intent","limit"`, `"next"`: `"next":"execute","next"`,
	} {
		if _, a := w.interpret([]byte(strings.Replace(sequenceAnswer, old, bad, 1)), false); a != nil {
			t.Errorf("accepted %s -> %s", old, bad)
		}
	}
	coverage := []byte(strings.Replace(sequenceAnswer, "outcome", "coverage", 1))
	if _, a := w.interpret(coverage, false); a != nil {
		t.Fatal("invented retention gap")
	}
	if _, a := w.interpret(coverage, true); a == nil {
		t.Fatal("missing coverage not recognized")
	}
	w.append(ReviewEvent{"last", 1, []string{"scanner"}})
	if arg, ok := w.argument("repeat", []string{"0:scan", "4:scan"}); !ok || arg.Evidence[1].Gap != "reversed" {
		t.Fatal(arg)
	}
}
