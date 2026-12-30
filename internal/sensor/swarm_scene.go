package sensor

import (
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/bizsim"
	"github.com/Coff0xc/sahara/internal/swarm"
)

// Guarded by swarmRuntime.mu so a route replacement and its clock are
// installed together. Unix is supplied by control, elapsed time by the
// local monotonic clock. The clock never uses a visitor-provided timestamp.
type businessClock struct {
	generation int
	revision   int
	confirmed  bool
	scene      bizsim.Scene
	received   time.Time
	epoch      int64
	high       int64
}

func (c *businessClock) advance(now time.Time) time.Time {
	c.high = max(c.high, c.epoch+int64(now.Sub(c.received)/time.Second))
	return time.Unix(c.high, 0).UTC()
}

func (c *businessClock) apply(update *swarm.SceneUpdate, generation int, now time.Time) {
	if generation != c.generation {
		*c = businessClock{generation: generation}
	}
	if update == nil || !update.Valid() {
		// Older hubs or an unreadable control store must not keep serving
		// a stale scenario. Retain the revision watermark through a downgrade.
		c.confirmed = false
		return
	}
	if update.Revision < c.revision {
		return
	}
	var next bizsim.Scene
	if update.Active != nil {
		next = update.Active.Clone()
	}
	old := c.scene
	if update.Revision == c.revision && (next.Version != old.Version || next.StartUnix != old.StartUnix ||
		next.Seed != old.Seed || next.TickSeconds != old.TickSeconds || !slices.Equal(next.Industries, old.Industries) ||
		!slices.Equal(next.Events, old.Events)) {
		return
	}
	if c.confirmed && old.Version == next.Version && now.Sub(c.received) <= policyStaleAfter {
		c.advance(now)
	}
	if next.Version != old.Version {
		c.high = 0
	}
	c.scene = next
	c.epoch = update.Unix
	c.high = max(c.high, c.epoch)
	c.received = now
	c.revision = update.Revision
	c.confirmed = true
}

func (v *Runtime) sceneNow() time.Time {
	if v.now != nil {
		return v.now()
	}
	return time.Now()
}

func (v *Runtime) businessClock() (bizsim.Scene, time.Time) {
	now := v.sceneNow()
	s := &v.swarm
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.scene.current(now)
}

func (c *businessClock) current(now time.Time) (bizsim.Scene, time.Time) {
	if !c.confirmed || c.scene.Version == 0 || now.Sub(c.received) > policyStaleAfter {
		return bizsim.Scene{}, now
	}
	return c.scene.Clone(), c.advance(now)
}

func (v *Runtime) sceneReceipt(report *swarm.Report) *swarm.SceneReceipt {
	now := v.sceneNow()
	s := &v.swarm
	s.mu.Lock()
	defer s.mu.Unlock()
	c := &s.scene
	if !c.confirmed || report.Generation != c.generation || report.Revision != s.applied.Revision || now.Sub(c.received) > policyStaleAfter {
		return nil
	}
	return &swarm.SceneReceipt{Revision: c.revision, Version: c.scene.Version, Tick: c.scene.Tick(c.advance(now))}
}
