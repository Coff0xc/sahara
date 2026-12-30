package store

import (
	"container/list"
	"context"
	"errors"
	"sync"
	"time"
)

const maxWritePending = 256

// ErrWriteQueueFull means an ordinary write was refused before obtaining the
// in-process writer. Its transaction callback did not run.
var ErrWriteQueueFull = errors.New("control write queue full")

type writerWaiter struct {
	ready   chan struct{}
	queued  time.Time
	limited bool
	element *list.Element
}

// writerGate provides exclusive FIFO handoff across observations, ordinary
// writes and local checkpoint maintenance. Its zero value is ready for use.
// Ordinary writers have a separate bounded allowance; an already admitted
// ingest group and the single checkpoint worker do not compete for slots.
type writerGate struct {
	mu      sync.Mutex
	held    bool
	waiters list.List
	limited int
}

func (g *writerGate) TryLock() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.held {
		return false
	}
	g.held = true
	return true
}

func (g *writerGate) Lock() {
	// An unconditional internal lock cannot return an admission error.
	_ = g.lock(context.Background(), false)
}

func (g *writerGate) lock(ctx context.Context, limited bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	g.mu.Lock()
	if err := ctx.Err(); err != nil {
		g.mu.Unlock()
		return err
	}
	if !g.held {
		g.held = true
		g.mu.Unlock()
		return nil
	}
	if limited && g.limited >= maxWritePending {
		g.mu.Unlock()
		return ErrWriteQueueFull
	}
	w := &writerWaiter{ready: make(chan struct{}), queued: time.Now(), limited: limited}
	w.element = g.waiters.PushBack(w)
	if limited {
		g.limited++
	}
	g.mu.Unlock()
	select {
	case <-w.ready:
		if err := ctx.Err(); err != nil {
			g.Unlock()
			return err
		}
		return nil
	case <-ctx.Done():
		g.mu.Lock()
		if w.element != nil {
			g.remove(w)
		} else {
			// We own a handoff that raced with cancellation. Pass ownership
			// onward rather than returning with an invisible held writer.
			g.release()
		}
		g.mu.Unlock()
		return ctx.Err()
	}
}

func (g *writerGate) Unlock() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.release()
}

// release and remove must hold g.mu. A granted waiter stays the exclusive
// owner even until its caller is scheduled, so TryLock cannot overtake it.
func (g *writerGate) release() {
	if !g.held {
		panic("unlock of unlocked writer gate")
	}
	if first := g.waiters.Front(); first != nil {
		w := first.Value.(*writerWaiter)
		g.remove(w)
		close(w.ready)
		return
	}
	g.held = false
}

func (g *writerGate) remove(w *writerWaiter) {
	g.waiters.Remove(w.element)
	w.element = nil
	if w.limited {
		g.limited--
	}
}

func (g *writerGate) pending() (all, ordinary uint64, oldest time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if first := g.waiters.Front(); first != nil {
		oldest = time.Since(first.Value.(*writerWaiter).queued)
	}
	return uint64(g.waiters.Len()), uint64(g.limited), oldest
}
