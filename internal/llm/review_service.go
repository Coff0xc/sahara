package llm

import (
	"sync"
	"time"
)

const (
	reviewCooldown  = 30 * time.Second
	reviewFreshness = 5 * time.Minute
)

// ReviewService belongs to one control server. All review slots share the
// outage window, but never cache a prompt, an answer or an operator identity.
type ReviewService struct {
	mu                 sync.Mutex
	generation         uint64
	until, lastSuccess time.Time
	probing            bool
	failures, outages  int
	lastReason         string
}

type ReviewServiceStatus struct {
	State         string `json:"state"`
	RecentSuccess bool   `json:"recent_success"`
	LastReason    string `json:"last_reason,omitempty"`
	RetryAfter    int    `json:"retry_after,omitempty"`
}

// Status is passive. Only a normal, authorized, budgeted call can probe.
func (s *ReviewService) Status() ReviewServiceStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	status := ReviewServiceStatus{State: "closed", LastReason: s.lastReason}
	switch {
	case s.probing:
		status.State = "probing"
	case now.Before(s.until):
		status.State = "open"
		status.RetryAfter = int((s.until.Sub(now) + time.Second - 1) / time.Second)
	case !s.until.IsZero():
		status.State = "half_open"
	case s.lastReason == "accepted":
		status.RecentSuccess = now.Sub(s.lastSuccess) < reviewFreshness
	}
	return status
}

func (s *ReviewService) begin() (uint64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.probing || time.Now().Before(s.until) {
		return 0, false
	}
	s.probing = !s.until.IsZero()
	return s.generation, true
}

// The generation fences off calls already in flight when the circuit opened.
// A denied reservation never consumes the probe or implies recovery.
func (s *ReviewService) finish(generation uint64, attempted bool, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if generation != s.generation {
		return
	}
	probe := s.probing
	s.probing = false
	if !attempted {
		return
	}
	now := time.Now()
	if reason == "accepted" {
		s.lastReason, s.lastSuccess = "accepted", now
		s.failures, s.outages, s.until = 0, 0, time.Time{}
		return
	}
	if reason == "canceled" && !probe {
		return
	}
	s.lastReason = reason
	s.failures++
	// Since the last accepted receipt, count task-dependent rejections
	// towards the total only. Mixed outcomes have no ordering bias.
	if reason != "invalid_response" && reason != "budget_exceeded" {
		s.outages++
	}
	if probe || s.outages >= 3 || s.failures >= 5 {
		s.generation++
		s.until = now.Add(reviewCooldown)
	}
}
