package llm

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func sampleAdvisory() ReviewAdvisory {
	return ReviewAdvisory{"CVE-2024-0000000", "2024-01-02T00:00:00Z", "Private Issuer", "产品一", "http", []string{"sql_probe", "sensitive_path"}}
}

func TestAdvisoryValidation(t *testing.T) {
	now := time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)
	a := sampleAdvisory()
	for _, feed := range [][]ReviewAdvisory{nil, {}, {a}} {
		if err := ValidateAdvisories(feed, now); err != nil {
			t.Fatal(err)
		}
	}
	for _, feed := range [][]ReviewAdvisory{{a, a}, make([]ReviewAdvisory, 501)} {
		if ValidateAdvisories(feed, now) == nil {
			t.Fatal("accepted duplicate or oversized feed")
		}
	}
	for name, edit := range map[string]func(*ReviewAdvisory){
		"bad id":       func(b *ReviewAdvisory) { b.ID = "CVE-200-1234" },
		"future":       func(b *ReviewAdvisory) { b.Published = "2024-01-02T00:00:01Z" },
		"invalid day":  func(b *ReviewAdvisory) { b.Published = "2023-02-29T00:00:00Z" },
		"milliseconds": func(b *ReviewAdvisory) { b.Published = "2024-01-01T00:00:00.000Z" },
		"issuer":       func(b *ReviewAdvisory) { b.Issuer = "  " },
		"product":      func(b *ReviewAdvisory) { b.Product = strings.Repeat("英", 73) },
		"protocol":     func(b *ReviewAdvisory) { b.Protocol = "ftp" },
		"unknown":      func(b *ReviewAdvisory) { b.Signals = []string{"sql_probe", "unknown_marker"} },
		"duplicate":    func(b *ReviewAdvisory) { b.Signals = []string{"sql_probe", "sql_probe"} },
		"missing":      func(b *ReviewAdvisory) { b.Signals = []string{"scanner", "agent_trace"} },
	} {
		b := a
		edit(&b)
		if ValidateAdvisories([]ReviewAdvisory{b}, now) == nil {
			t.Errorf("accepted %s", name)
		}
	}
	raw, _ := json.Marshal(a)
	for _, extra := range []string{`"id":"other",`, `"freeform":"untrusted",`} {
		var b ReviewAdvisory
		if json.Unmarshal([]byte("{"+extra+string(raw[1:])), &b) == nil {
			t.Error("accepted extra field")
		}
	}
	var b ReviewAdvisory
	if json.Unmarshal([]byte(strings.Replace(string(raw), `"id"`, `"ID"`, 1)), &b) == nil {
		t.Error("accepted uppercase key")
	}
	if err := json.Unmarshal(raw, &b); err != nil || !reflect.DeepEqual(a, b) {
		t.Fatal("round trip failed", err)
	}
}

func TestReviewActivityRequiresOneEventAndProtocol(t *testing.T) {
	a := sampleAdvisory()
	published, _ := time.Parse(publishedLayout, a.Published)
	date := float64(published.Unix())
	check := func(proto string, events ...ReviewEvent) ActivityReview {
		t.Helper()
		got, err := ReviewActivity(t.Context(), events, proto, []ReviewAdvisory{a}, AdviceConfig{})
		if err != nil || got.Source != "deterministic" || got.Reason != "disabled" {
			t.Fatalf("offline: %+v, %v", got, err)
		}
		return got
	}
	const window = 30 * 86400
	for _, d := range []float64{-window - .1, -window, -.1, 0, window, window + .1} {
		got := check("http", ReviewEvent{"evt", date + d, a.Signals})
		if (len(got.Before) == 1) != (d >= -window && d < 0) || (len(got.After) == 1) != (d >= 0 && d <= window) {
			t.Fatalf("delta %v: %+v", d, got)
		}
	}
	wrong := check("ssh", ReviewEvent{"a", date, a.Signals})
	separate := check("http", ReviewEvent{"a", date, a.Signals[:1]}, ReviewEvent{"b", date, a.Signals[1:]})
	duplicate := check("http", ReviewEvent{"a", date, a.Signals[:1]}, ReviewEvent{"a", date, a.Signals})
	invalid := check("http", ReviewEvent{"", date, a.Signals}, ReviewEvent{"b", math.NaN(), a.Signals})
	if len(wrong.After)+len(separate.After)+len(duplicate.After)+len(invalid.After) != 0 || invalid.Tasks[0] != "check_event_gap" || duplicate.Tasks[0] != "check_event_gap" {
		t.Fatal("unsupported evidence accepted")
	}
	feed := make([]ReviewAdvisory, 40)
	for i := range feed {
		feed[i] = a
		feed[i].ID = fmt.Sprintf("CVE-2024-%04d", i)
	}
	got, err := ReviewActivity(t.Context(), []ReviewEvent{{"a", date - 1, a.Signals}, {"b", date, a.Signals}}, "http", feed, AdviceConfig{})
	if err != nil || len(got.Before) != 32 || len(got.After) != 0 {
		t.Fatal("overlap order or cap", err, got)
	}
}

func TestReviewActivityRanksOnlyLocalTasks(t *testing.T) {
	a := sampleAdvisory()
	b := a
	b.ID = "CVE-2024-1234567"
	b.Published = "2024-01-01T00:00:00Z"
	feed := []ReviewAdvisory{a, b}
	events := []ReviewEvent{{"private-event", 1704110400, []string{"sql_probe", "sensitive_path", "agent_trace", "192.0.2.33", "private-input", "semantic_followup"}}}
	run := func(cfg AdviceConfig) ActivityReview {
		t.Helper()
		got, err := ReviewActivity(t.Context(), events, "http", feed, cfg)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	base := run(AdviceConfig{})
	if len(base.Matches) != 2 || base.Matches[0].Observed != events[0].Created || base.Matches[0].Published != a.Published ||
		base.Matches[1].Advisory != b.ID || !slices.Equal(base.Matches[1].Signals, b.Signals) {
		t.Fatal("missing local disclosure evidence", base.Matches)
	}
	if !slices.Equal(base.Before, []string{a.ID}) || !slices.Equal(base.After, []string{b.ID}) ||
		!slices.Equal(base.Signals, []string{"agent_trace", "semantic_followup", "sensitive_path", "sql_probe"}) ||
		!slices.Equal(base.Tasks, []string{"review_before", "review_after", "review_automation", "review_anomaly", "trace_origin", "review_alternative"}) {
		t.Fatalf("offline tasks: %+v", base)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		for _, s := range []string{a.Issuer, a.Product, "CVE-", a.Published, "private-", "192.0.2.33", "sql_probe", "agent_trace", "1704110400"} {
			if strings.Contains(string(raw), s) {
				t.Errorf("sent local data: %s", s)
			}
		}
		for _, s := range []string{"before_disclosure", "after_disclosure", "tool_marker", "context_reuse"} {
			if !strings.Contains(string(raw), s) {
				t.Errorf("missing enum %s", s)
			}
		}
		switch r.URL.Path {
		case "/rank":
			_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"[5,4,3,2,1,0]"},"finish_reason":"stop"}]}`)
		case "/invalid":
			_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"[5,4,3,2,1,1]"},"finish_reason":"stop"}]}`)
		default:
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer server.Close()
	model := run(AdviceConfig{Endpoint: server.URL + "/rank", Model: "local", Timeout: time.Second})
	want := base
	want.Tasks = slices.Clone(base.Tasks)
	slices.Reverse(want.Tasks)
	want.Source = "model"
	want.Reason = "ranked"
	if !reflect.DeepEqual(model, want) {
		t.Fatalf("changed more than task order: %+v", model)
	}
	for url, reason := range map[string]string{
		server.URL + "/invalid": "invalid_response", server.URL + "/offline": "unavailable",
		"https://192.0.2.1:443/rank": "invalid_config", "http://localhost:80/review": "invalid_config",
	} {
		got := run(AdviceConfig{Endpoint: url, Model: "local", Timeout: time.Second})
		want = base
		want.Reason = reason
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("fallback %s: %+v", reason, got)
		}
	}
	if _, err := ReviewActivity(t.Context(), events, "http", []ReviewAdvisory{a, a}, AdviceConfig{}); err == nil {
		t.Fatal("accepted invalid feed")
	}
}
