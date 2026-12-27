package control

import (
	"net/http"
	"sync"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/insider"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/nodes"
)

// A local dead-letter review may ask about a specific clock rejection. No
// credentials, action text, evidence or other devices' history are returned.
// This is advisory only. It never inserts an event or authorizes delivery.
type agentPreflight struct {
	SensorID   string  `json:"sensor_id"`
	EventID    string  `json:"event_id"`
	ObservedAt float64 `json:"observed_at"`
}

type agentClockKey struct {
	agentPreflight
	version int
}

type agentRejectionCache struct {
	mu    sync.Mutex
	items map[agentClockKey]time.Time
}

const (
	agentRecheckWindow = 10 * time.Minute
	maxClockRejections = 4096
)

func (c *agentRejectionCache) remember(identity nodes.Identity, action insider.Action, now time.Time) {
	// The only self-correcting 422 is a valid record dated just ahead of
	// the center. An expired, malformed or conflicting event stays isolated.
	if identity.Version < 1 || action.ObservedAt <= model.Epoch(now.Add(2*time.Minute)) ||
		action.ObservedAt > model.Epoch(now.Add(agentRecheckWindow)) ||
		action.Validate(now.Add(agentRecheckWindow)) != nil {
		return
	}
	key := agentClockKey{agentPreflight{identity.ID + "-agent", action.EventID, action.ObservedAt}, identity.Version}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.items == nil {
		c.items = make(map[agentClockKey]time.Time)
	}
	if len(c.items) >= maxClockRejections {
		c.sweepLocked(now)
		if len(c.items) >= maxClockRejections {
			return
		}
	}
	c.items[key] = now.Add(2 * agentRecheckWindow)
}

func (c *agentRejectionCache) sweep(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sweepLocked(now)
}

func (c *agentRejectionCache) sweepLocked(now time.Time) {
	minimum := model.Epoch(now.Add(-agentRecheckWindow))
	for key, expiry := range c.items {
		if !now.Before(expiry) || key.ObservedAt < minimum {
			delete(c.items, key)
		}
	}
}

func (c *agentRejectionCache) allows(key agentClockKey, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	expires, ok := c.items[key]
	if !ok {
		return false
	}
	if !now.Before(expires) || key.ObservedAt < model.Epoch(now.Add(-agentRecheckWindow)) {
		delete(c.items, key)
		return false
	}
	return key.ObservedAt <= model.Epoch(now)
}

func (s *Server) preflightAgentAction(w http.ResponseWriter, r *http.Request) {
	identity, registered := identityFrom(r.Context())
	if !registered {
		api.Error(w, http.StatusForbidden, "registered_node_required")
		return
	}
	var input agentPreflight
	if !api.DecodeJSON(w, r, &input, 1024) {
		return
	}
	deny := func() { api.Error(w, http.StatusConflict, "agent_review_unavailable") }
	key := agentClockKey{input, identity.Version}
	now := time.Now()
	if !identity.Owns(input.SensorID, "agent") || !s.agentRejections.allows(key, now) ||
		s.Config.RetentionDays < 1 || input.ObservedAt < model.Epoch(now.Add(-24*time.Hour*time.Duration(s.Config.RetentionDays))) ||
		!s.storageStatus(r.Context()).Ready {
		deny()
		return
	}
	ok, err := s.Store.AgentReviewEligible(r.Context(), identity.ID, identity.Version, input.EventID, s.Config.MaxEvents, now)
	if err != nil || !ok || !s.agentRejections.allows(key, time.Now()) {
		deny()
		return
	}
	api.JSON(w, http.StatusOK, map[string]string{"status": "eligible", "event_id": input.EventID})
}
