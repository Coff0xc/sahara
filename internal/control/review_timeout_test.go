package control

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/delivery"
)

type reviewDeadlineRecorder struct {
	*httptest.ResponseRecorder
	writeDeadline time.Time
}

func (r *reviewDeadlineRecorder) SetWriteDeadline(deadline time.Time) error {
	r.writeDeadline = deadline
	return nil
}

func TestReviewRouteDeadlines(t *testing.T) {
	s := &Server{Config: config.Config{ReviewTimeout: 120 * time.Second}, gate: api.NewGate(1), limiter: delivery.NewRateLimiter(50)}
	mux := http.NewServeMux()
	var deadline time.Time
	for _, route := range []string{manualReviewRoute, assistantReasonRoute, swarmAdviceRoute, "POST /ordinary"} {
		mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
			deadline, _ = r.Context().Deadline()
		})
	}
	handler := s.bounded(mux)
	for _, path := range []string{"/api/v1/sessions/id/review", "/api/v1/assistant/reason", "/api/v1/swarm/advice", "/ordinary"} {
		w := &reviewDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		before := time.Now()
		deadline = time.Time{}
		handler.ServeHTTP(w, httptest.NewRequest("POST", path, nil))
		if path == "/ordinary" {
			if !w.writeDeadline.IsZero() || deadline.Before(before.Add(18*time.Second)) || deadline.After(time.Now().Add(18*time.Second)) {
				t.Fatal("ordinary limits changed")
			}
		} else if deadline.Before(before.Add(130*time.Second)) || w.writeDeadline.Before(deadline.Add(4*time.Second)) {
			t.Fatalf("%s: deadline %v, write %v", path, deadline, w.writeDeadline)
		}
	}
	parent, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(parent, "POST", "/api/v1/assistant/reason", nil))
	if want, _ := parent.Deadline(); !deadline.Equal(want) {
		t.Fatal("parent deadline lost")
	}
}

func TestReviewTimeoutPendingOnce(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		calls.Add(1)
		select {
		case <-r.Context().Done():
		case <-time.After(4 * time.Second):
			t.Error("provider request was not canceled")
		}
	}))
	defer provider.Close()
	f := newControlFixtureWithConfig(t, func(c *config.Config) {
		c.ReviewURL, c.ReviewModel, c.ReviewTimeout = provider.URL+"/rank", "local-review", 500*time.Millisecond
	})
	setReviewLaneRule(t, f, 1, true)
	normalReviewEvidence(t, f, 1)
	first := automationTick(t, f)
	if first.Pending == nil || first.Pending.Reason != "timeout" || first.Pending.Retryable || !first.Pending.Reserved || first.Pending.CallID == "" || len(first.Runs) != 0 {
		t.Fatal("timeout did not retain the pending reservation", first.Pending)
	}
	next := automationTick(t, f)
	if calls.Load() != 1 || next.Pending == nil || next.Pending.CallID != first.Pending.CallID || next.Rule.Cursor != first.Rule.Cursor || len(next.Runs) != 0 {
		t.Fatal("timed out call was retried or marked complete")
	}
}

func TestReviewDefaultAllowsSlowResponse(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(3200 * time.Millisecond):
			writeReviewAnalysis(w, "[0,1]", "0:other", nil)
		}
	}))
	defer provider.Close()
	f := newControlFixtureWithConfig(t, func(c *config.Config) {
		c.ReviewURL, c.ReviewModel = provider.URL+"/rank", "local-review"
	})
	setReviewLaneRule(t, f, 1, true)
	normalReviewEvidence(t, f, 1)
	before := time.Now()
	got := automationTick(t, f)
	if got.Pending != nil || len(got.Runs) != 1 || got.Runs[0].Result.Source != "model" || got.Runs[0].Result.Analysis == nil {
		t.Fatal("valid delayed response did not complete", got.Pending)
	}
	var expiry int64
	if err := f.server.Store.DB.QueryRow("SELECT expires_ms FROM review_readonly_claims WHERE slot=1").Scan(&expiry); err != nil || expiry < before.Add(75*time.Second).UnixMilli() {
		t.Fatal("claim did not cover the model and local settlement", err)
	}
}
