package sensor

import (
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/swarm"
)

// The in-memory queue is a fallback for nodes without a writable outbox.
// Only queue operations run under swarmRuntime.mu, never disk or network I/O.
const businessCommitLimit = 4096

type businessCommit struct {
	event string
	at    time.Time
}

type businessCommitQueue struct {
	generation int
	pending    []businessCommit
	seen       map[string]bool
}

func (q *businessCommitQueue) dropFirst() {
	delete(q.seen, q.pending[0].event)
	q.pending[0] = businessCommit{}
	q.pending = q.pending[1:]
}

func (q *businessCommitQueue) expire(now time.Time) {
	// Failed inserts can finish out of order.
	q.pending = slices.DeleteFunc(q.pending, func(c businessCommit) bool {
		if now.Sub(c.at) < time.Hour {
			return false
		}
		delete(q.seen, c.event)
		return true
	})
}

func (v *Runtime) confirmBusiness(flow *model.SimFlow, generation int) {
	if flow == nil || flow.Kind != "business" || flow.Group == "" || flow.Status != 200 || flow.Code != "ok" ||
		flow.Replayed || flow.Action == "list" || flow.Action == "history" || flow.Action == "transition" ||
		!validBusinessEvent(flow.AdmittedEvent) || flow.Summary() == "simflow invalid" {
		return
	}
	s := &v.swarm
	s.mu.Lock()
	current := s.applied.Generation
	s.mu.Unlock()
	if generation < 1 || generation != current {
		return
	}
	c := businessCommit{event: flow.AdmittedEvent, at: v.sceneNow()}
	if v.storeBusinessCommit(generation, c) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if generation != s.applied.Generation {
		return
	}
	q := &s.commits
	if q.generation != generation {
		*q = businessCommitQueue{generation: generation, seen: make(map[string]bool)}
	}
	now := v.sceneNow()
	q.expire(now)
	if q.seen[c.event] {
		return
	}
	if len(q.pending) >= businessCommitLimit {
		q.dropFirst()
	}
	q.pending = append(q.pending, c)
	q.seen[c.event] = true
}

func (v *Runtime) businessCommitBatch() *swarm.BusinessCommits {
	s := &v.swarm
	s.mu.Lock()
	generation := s.applied.Generation
	s.mu.Unlock()
	events := v.storedBusinessEvents(generation, v.sceneNow())
	s.mu.Lock()
	defer s.mu.Unlock()
	q := &s.commits
	q.expire(v.sceneNow())
	if generation < 1 || generation != s.applied.Generation {
		return nil
	}
	if q.generation == generation {
		for _, c := range q.pending {
			if len(events) >= swarm.MaxBusinessCommits {
				break
			}
			if !slices.Contains(events, c.event) {
				events = append(events, c.event)
			}
		}
	}
	if len(events) == 0 {
		return nil
	}
	return &swarm.BusinessCommits{Generation: generation, Events: events}
}

// A batch can expire or be evicted while a heartbeat is in flight. Never
// remove later commits by count or acknowledge a replacement generation.
func (v *Runtime) acknowledgeBusinessCommits(batch *swarm.BusinessCommits) {
	if batch == nil || !batch.Valid() {
		return
	}
	v.removeBusinessEvents(batch)
	s := &v.swarm
	s.mu.Lock()
	defer s.mu.Unlock()
	q := &s.commits
	if q.generation != batch.Generation {
		return
	}
	q.pending = slices.DeleteFunc(q.pending, func(c businessCommit) bool {
		if !slices.Contains(batch.Events, c.event) {
			return false
		}
		delete(q.seen, c.event)
		return true
	})
}
