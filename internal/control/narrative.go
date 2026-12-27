package control

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
)

type narrativeFlights struct {
	mu      sync.Mutex
	pending map[string]*narrativeFlight
}

type narrativeFlight struct {
	done  chan struct{}
	reply model.Reply
	err   error
}

func (value *Server) resolveNarrative(ctx context.Context, eventID, transport string, fallback model.Reply) (model.Reply, error) {
	flights := &value.narratives
	flights.mu.Lock()
	if existing := flights.pending[eventID]; existing != nil {
		flights.mu.Unlock()
		select {
		case <-existing.done:
			return existing.reply, existing.err
		case <-ctx.Done():
			return model.Reply{}, ctx.Err()
		}
	}
	current := &narrativeFlight{done: make(chan struct{}), err: errors.New("narrative resolution interrupted")}
	if flights.pending == nil {
		flights.pending = make(map[string]*narrativeFlight)
	}
	flights.pending[eventID] = current
	flights.mu.Unlock()
	defer func() {
		flights.mu.Lock()
		delete(flights.pending, eventID)
		close(current.done)
		flights.mu.Unlock()
	}()
	// A disconnected retry must not cancel a reply shared by other callers.
	// The provider gets its own deadline, leaving bounded time to save fallback.
	durable, cancel := context.WithTimeout(context.WithoutCancel(ctx), value.Config.LLMTimeout+2*time.Second)
	defer cancel()
	current.reply, current.err = value.completeNarrative(durable, eventID, transport, fallback)
	return current.reply, current.err
}

func (value *Server) completeNarrative(ctx context.Context, eventID, transport string, fallback model.Reply) (model.Reply, error) {
	if cached, found, err := value.Store.CachedReply(ctx, eventID); err != nil || found {
		return cached, err
	}
	budget, cancel := context.WithTimeout(ctx, value.Config.LLMTimeout)
	message, err := value.Broker.Narrative(budget, fallback.SessionID, transport)
	cancel()
	if err != nil {
		// Budget and request preparation can fail independently of the
		// fallback write. Transport failures are counted in the broker.
		if !value.storageInterrupted(err) {
			value.narrativeFailures.Add(1)
		}
	} else if message != "" {
		fallback.Body, fallback.Source = message, "llm"
	}
	return value.Store.FinalizeEventReply(ctx, eventID, fallback)
}
