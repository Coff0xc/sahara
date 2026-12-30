package sensor

import (
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/simflow"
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
	oldest     time.Time
}

func (q *businessCommitQueue) dropFirst() {
	delete(q.seen, q.pending[0].event)
	q.pending[0] = businessCommit{}
	q.pending = q.pending[1:]
}

func (q *businessCommitQueue) expire(now time.Time) {
	if len(q.pending) == 0 || now.Sub(q.oldest) < time.Hour {
		return
	}
	q.oldest = time.Time{}
	// Failed inserts can finish out of order.
	q.pending = slices.DeleteFunc(q.pending, func(c businessCommit) bool {
		if now.Sub(c.at) < time.Hour {
			if q.oldest.IsZero() || c.at.Before(q.oldest) {
				q.oldest = c.at
			}
			return false
		}
		delete(q.seen, c.event)
		return true
	})
}

// Use the generation that admitted this operation. A concurrent publication
// change must never reassign the receipt or separate it from a shared write.
func (v *Runtime) businessConfirmation(flow *model.SimFlow, generation int) *simflow.BusinessConfirmation {
	if generation < 1 || flow == nil || flow.Kind != "business" || flow.Group == "" || flow.Status != 200 || flow.Code != "ok" ||
		flow.Replayed || flow.Action == "list" || flow.Action == "history" || flow.Action == "transition" ||
		!validBusinessEvent(flow.AdmittedEvent) || flow.Summary() == "simflow invalid" {
		return nil
	}
	return &simflow.BusinessConfirmation{
		Owner: v.businessCommitOwner(), Generation: generation, Event: flow.AdmittedEvent, At: v.sceneNow(),
	}
}

func (v *Runtime) confirmBusiness(flow *model.SimFlow, generation int) {
	s := &v.swarm
	s.mu.Lock()
	current := s.applied.Generation
	s.mu.Unlock()
	if generation != current {
		return
	}
	ref := v.businessConfirmation(flow, generation)
	if ref == nil || v.storeBusinessCommit(ref) {
		return
	}
	c := businessCommit{event: ref.Event, at: ref.At}
	now := v.sceneNow()
	s.mu.Lock()
	defer s.mu.Unlock()
	if generation != s.applied.Generation {
		return
	}
	q := &s.commits
	if q.generation != generation {
		*q = businessCommitQueue{generation: generation, seen: make(map[string]bool)}
	}
	q.expire(now)
	if q.seen[c.event] {
		return
	}
	if len(q.pending) >= businessCommitLimit {
		q.dropFirst()
	}
	if len(q.pending) == 0 || c.at.Before(q.oldest) {
		q.oldest = c.at
	}
	q.pending = append(q.pending, c)
	q.seen[c.event] = true
}

// The wire batch contains only generation and opaque event IDs. Retain the
// source of each ID locally so an ACK never writes to an unrelated database.
type businessDelivery struct {
	swarm.BusinessCommits
	owner          string
	ledger, outbox []string
}

func (v *Runtime) businessCommitBatch() *businessDelivery {
	s := &v.swarm
	s.mu.Lock()
	generation := s.applied.Generation
	s.mu.Unlock()
	if generation < 1 {
		return nil
	}
	owner, now := v.businessCommitOwner(), v.sceneNow()
	const limit = swarm.MaxBusinessCommits
	// A temporarily unavailable source must not block the other queues.
	var ledger []string
	if v.simFlow != nil {
		ledger, _ = v.simFlow.PendingBusinessCommits(owner, generation, now, limit)
	}
	outbox := v.storedBusinessEvents(owner, generation, now)
	var memory [limit]string
	n := 0
	s.mu.Lock()
	if generation != s.applied.Generation {
		s.mu.Unlock()
		return nil
	}
	if q := &s.commits; q.generation == generation {
		q.expire(now)
		n = min(limit, len(q.pending))
		for i := range n {
			memory[i] = q.pending[i].event
		}
	}
	s.mu.Unlock()
	if len(ledger)+len(outbox)+n == 0 {
		return nil
	}
	// Round-robin preserves each queue's order without starving an old
	// outbox or the fallback queue under sustained shared-workspace traffic.
	b := &businessDelivery{owner: owner}
	b.Generation = generation
	b.Events = make([]string, 0, limit)
	take := func(events []string, i int) bool {
		if i >= len(events) || len(b.Events) == limit {
			return false
		}
		if !slices.Contains(b.Events, events[i]) {
			b.Events = append(b.Events, events[i])
		}
		return true
	}
	for i := range max(len(ledger), len(outbox), n) {
		if take(ledger, i) {
			b.ledger = ledger[:i+1]
		}
		if take(outbox, i) {
			b.outbox = outbox[:i+1]
		}
		take(memory[:n], i)
	}
	return b
}

// A batch can expire or be evicted while a heartbeat is in flight. Never
// remove later commits by count or acknowledge a replacement generation.
func (v *Runtime) acknowledgeBusinessCommits(batch *businessDelivery) {
	if batch == nil || !batch.Valid() || batch.owner != v.businessCommitOwner() {
		return
	}
	// Lost deletes are retried on the next heartbeat. The center
	// deduplicates the same admission event across deliveries.
	if len(batch.ledger) != 0 && v.simFlow != nil {
		_ = v.simFlow.AcknowledgeBusinessCommits(batch.owner, batch.Generation, batch.ledger)
	}
	if len(batch.outbox) != 0 {
		v.removeBusinessEvents(batch)
	}
	s := &v.swarm
	s.mu.Lock()
	defer s.mu.Unlock()
	q := &s.commits
	if q.generation != batch.Generation || len(q.pending) == 0 {
		return
	}
	before := len(q.seen)
	for _, event := range batch.Events {
		delete(q.seen, event)
	}
	if len(q.seen) != before {
		q.pending = slices.DeleteFunc(q.pending, func(c businessCommit) bool { return !q.seen[c.event] })
	}
}
