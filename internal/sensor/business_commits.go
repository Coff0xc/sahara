package sensor

import (
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/swarm"
)

// Feedback is best effort. Keep only event references, bounded by age and
// count, separate from the durable ledger and observation delivery path.
// All queue operations run under swarmRuntime.mu, never during network I/O.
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
	for len(q.pending) > 0 && now.Sub(q.pending[0].at) >= time.Hour {
		q.dropFirst()
	}
}

func (v *Runtime) confirmBusiness(flow *model.SimFlow, generation int) {
	if flow == nil || flow.Kind != "business" || flow.Group == "" || flow.Status != 200 || flow.Code != "ok" ||
		flow.Replayed || flow.Action == "list" || flow.Action == "history" || flow.Action == "transition" ||
		flow.AdmittedEvent == "" || flow.Summary() == "simflow invalid" {
		return
	}
	s := &v.swarm
	s.mu.Lock()
	defer s.mu.Unlock()
	if generation < 1 || generation != s.applied.Generation {
		return
	}
	q := &s.commits
	if q.generation != generation {
		*q = businessCommitQueue{generation: generation, seen: make(map[string]bool)}
	}
	now := v.sceneNow()
	q.expire(now)
	if q.seen[flow.AdmittedEvent] {
		return
	}
	if len(q.pending) >= businessCommitLimit {
		q.dropFirst()
	}
	q.pending = append(q.pending, businessCommit{event: flow.AdmittedEvent, at: now})
	q.seen[flow.AdmittedEvent] = true
}

func (v *Runtime) businessCommitBatch() *swarm.BusinessCommits {
	s := &v.swarm
	s.mu.Lock()
	defer s.mu.Unlock()
	q := &s.commits
	q.expire(v.sceneNow())
	if len(q.pending) == 0 || s.applied.Generation != q.generation {
		return nil
	}
	batch := &swarm.BusinessCommits{Generation: q.generation}
	for _, c := range q.pending[:min(len(q.pending), swarm.MaxBusinessCommits)] {
		batch.Events = append(batch.Events, c.event)
	}
	return batch
}

// A batch can expire or be evicted while a heartbeat is in flight. Never
// remove later commits by count or acknowledge a replacement generation.
func (v *Runtime) acknowledgeBusinessCommits(batch *swarm.BusinessCommits) {
	s := &v.swarm
	s.mu.Lock()
	defer s.mu.Unlock()
	q := &s.commits
	if batch == nil || q.generation != batch.Generation {
		return
	}
	for len(q.pending) > 0 && slices.Contains(batch.Events, q.pending[0].event) {
		q.dropFirst()
	}
}
