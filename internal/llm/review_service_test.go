package llm

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/store"
)

func TestReviewServiceMixedFailures(t *testing.T) {
	for _, reasons := range [][]string{
		{"invalid_response", "invalid_response", "timeout", "provider_rejected", "timeout"},
		{"timeout", "provider_rejected", "invalid_response", "invalid_response", "timeout"},
		{"invalid_response", "invalid_response", "invalid_response", "invalid_response", "invalid_response"},
		{"timeout", "provider_rejected", "unavailable"},
	} {
		var s ReviewService
		late, _ := s.begin()
		for _, reason := range reasons {
			ticket, ok := s.begin()
			if !ok {
				t.Fatal("premature cooldown", reasons)
			}
			s.finish(ticket, true, reason)
		}
		s.finish(late, true, "accepted")
		if status := s.Status(); status.State != "open" || status.RecentSuccess {
			t.Fatal("missing cooldown or stale success", status)
		}
		s.until = time.Now().Add(-time.Second)
		ticket, ok := s.begin()
		if !ok {
			t.Fatal("missing probe")
		}
		s.finish(ticket, false, "daily_limit")
		if s.Status().State != "half_open" {
			t.Fatal("denied budget consumed probe")
		}
		ticket, _ = s.begin()
		s.finish(ticket, true, "audit_failed")
		if s.Status().State != "open" || s.Status().RecentSuccess {
			t.Fatal("unsettled probe admitted")
		}
	}
}

func TestReviewServiceSingleProbe(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "private", "control.db"), strings.Repeat("x", 48))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	started, release := make(chan struct{}, 1), make(chan struct{}, 1)
	var hits atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		started <- struct{}{}
		select {
		case <-r.Context().Done():
			return
		case <-release:
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"[1,0]"},"finish_reason":"stop"}]}`)
	}))
	defer provider.Close()
	defer close(release)
	s := &ReviewService{until: time.Now().Add(-time.Second)}
	run := func(slot int) AdviceResult {
		cfg := AdviceConfig{Endpoint: provider.URL + "/rank", Model: "local", Timeout: 5 * time.Second,
			Managed: &ManagedReviewBudget{Service: s, Gate: &atomic.Bool{}, Ledger: db, Slot: slot, RuleCap: 3, Limit: 3}}
		out, err := Advise(t.Context(), reviewAdviceFixture(), cfg)
		if err != nil {
			t.Error(err)
		}
		return out
	}
	done := make(chan AdviceResult, 1)
	go func() { done <- run(1) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("missing probe")
	}
	if got := s.Status(); got.State != "probing" || got.RecentSuccess {
		t.Fatal(got)
	}
	if out := run(2); out.Reserved || out.Reason != "circuit_open" || hits.Load() != 1 {
		t.Fatal(out)
	}
	release <- struct{}{}
	if out := <-done; !out.Reserved || out.Source != "model" || !s.Status().RecentSuccess {
		t.Fatal(out, s.Status())
	}
	page := readChoiceAudit(t, db)
	if page.ModelBudget.ReviewCallsToday != 1 || page.ModelCalls.UnreservedOutcomes != 1 || page.ModelCalls.ReviewSuccessWithExchange != 1 {
		t.Fatal("incorrect probe accounting", page.ModelCalls)
	}
	s.lastSuccess = time.Now().Add(-reviewFreshness)
	if s.Status().RecentSuccess {
		t.Fatal("stale service status")
	}
}
