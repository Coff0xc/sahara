package regional

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync/atomic"

	"github.com/Coff0xc/sahara/internal/enterprise"
)

// Replica is a site-scoped shadow HTTP adapter. No listeners are installed
// by default. The caller authenticates the peer and supplies the trusted
// server-side decision, directory and node generation. A request cannot set
// these values. Decide must be side-effect free, as the version can change.
type Replica struct {
	ledger                  *Ledger
	name                    string
	allow                   func(*http.Request, enterprise.EventScope, string) bool
	decide                  func(context.Context, Control, enterprise.EventInput) (Commit, error)
	writes, replays, errors atomic.Uint64
}

type Metrics struct {
	Instance string `json:"instance"`
	Commits  uint64 `json:"commits"`
	Replays  uint64 `json:"replays"`
	Refused  uint64 `json:"refused"`
}

func NewReplica(l *Ledger, id string, authorize func(*http.Request, enterprise.EventScope, string) bool, decide func(context.Context, Control, enterprise.EventInput) (Commit, error)) (*Replica, error) {
	if l == nil || l.writer.Term < 1 || !validID(id) || authorize == nil || decide == nil {
		return nil, ErrFenced
	}
	return &Replica{ledger: l, name: id, allow: authorize, decide: decide}, nil
}

func (a *Replica) Metrics() Metrics {
	return Metrics{a.name, a.writes.Load(), a.replays.Load(), a.errors.Load()}
}

// Reject JSON aliases for all fields before Go's case-insensitive matcher.
func decodeCommand(body io.Reader, dest any) bool {
	raw, err := io.ReadAll(io.LimitReader(body, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 || enterprise.Decode(bytes.NewReader(raw), dest) != nil {
		return false
	}
	var shape any
	if json.Unmarshal(raw, &shape) != nil {
		return false
	}
	return commandKeys(shape)
}
func commandKeys(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case []any:
		for _, el := range x {
			if !commandKeys(el) {
				return false
			}
		}
	case map[string]any:
		for k, el := range x {
			for _, r := range k {
				if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_') {
					return false
				}
			}
			if k == "signals" && el == nil {
				continue
			}
			if !commandKeys(el) {
				return false
			}
		}
	}
	return true
}

func (a *Replica) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	reject := func(status int) { a.errors.Add(1); w.WriteHeader(status) }
	op := r.Method + " " + r.URL.Path
	switch op {
	case "GET /state", "GET /metrics", "POST /changes", "POST /observations":
	default:
		reject(404)
		return
	}
	scope := a.ledger.writer.Scope
	if r.TLS == nil || r.URL.RawQuery != "" || !a.allow(r, scope, op) {
		reject(403)
		return
	}
	if op == "GET /metrics" {
		_ = json.NewEncoder(w).Encode(a.Metrics())
		return
	}
	var result any
	var err error
	var retry bool
	ctx := r.Context()
	switch op {
	case "POST /changes":
		var change Change
		if !decodeCommand(r.Body, &change) {
			reject(422)
			return
		}
		result, retry, err = a.ledger.Update(ctx, change)
	case "POST /observations":
		var event enterprise.EventInput
		if !decodeCommand(r.Body, &event) || event.Version != 2 || event.Origin != "exercise" || event.Observation.Validate() != nil {
			reject(422)
			return
		}
		var control Control
		control, err = a.ledger.Current(ctx)
		if err == nil {
			var prepared Commit
			prepared, err = a.decide(ctx, control, event)
			if err == nil {
				prepared.Input = event
				var ack Result
				ack, err = a.ledger.accept(ctx, scope, prepared, &control.Revision)
				retry, result = ack.Replayed, ack
			}
		}
	default:
		result, err = a.ledger.Current(ctx)
	}
	if err != nil {
		switch {
		case errors.Is(err, ErrConflict), errors.Is(err, ErrFenced):
			reject(409)
		case errors.Is(err, enterprise.ErrScope), errors.Is(err, enterprise.ErrEvent):
			reject(422)
		default:
			reject(503)
		}
		return
	}
	if r.Method == "POST" {
		if retry {
			a.replays.Add(1)
			w.Header().Set("X-Sahara-Replay", "true")
		} else {
			a.writes.Add(1)
		}
	}
	_ = json.NewEncoder(w).Encode(result)
}
