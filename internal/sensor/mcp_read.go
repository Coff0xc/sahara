package sensor

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"math/bits"
	"net/http"
	"sync/atomic"
	"time"
)

// Reserve most HTTP capacity for other traffic, including DELETE and explicit
// cancellation. The read budget includes time spent in the HTTP body reader.
const (
	maxMCPReads           = 16
	maxMCPReadsPerSession = 4
	mcpReadTimeout        = 8 * time.Second
)

var (
	errMCPCancelled = errors.New("MCP read cancelled")
	errMCPEnded     = errors.New("MCP session ended")
)

type mcpReadMetrics struct {
	refused, conflicts, cancelled, ignored, timeout, disconnected atomic.Uint64
	streams, completed, interrupted, progress                     atomic.Uint64
}

func (sessions *mcpSessions) status(now int64) map[string]uint64 {
	sessions.mu.Lock()
	defer sessions.mu.Unlock()
	var active, subscriptions uint64
	for key, expiry := range sessions.expires {
		if expiry > now {
			active++
			if watch := sessions.watches[key]; watch != nil {
				subscriptions += uint64(bits.OnesCount8(uint8(watch.selected)))
			}
		}
	}
	m := &sessions.metrics
	f := &sessions.feedStats
	status := map[string]uint64{
		"subscriptions": subscriptions, "subscription_limit_per_session": 3,
		"feeds_active": uint64(sessions.feeds), "feed_limit": maxMCPFeeds,
		"feeds_started": f.started.Load(), "feeds_refused": f.refused.Load(),
		"feeds_conflicted": f.conflicts.Load(), "feeds_resumed": f.resumed.Load(),
		"resource_updates_sent": f.updates.Load(), "resource_updates_replayed": f.replayed.Load(),
		"feed_write_failures": f.failed.Load(),
		"sessions":            active, "session_limit": maxMCPSessions,
		"reads_active": uint64(len(sessions.reads) + sessions.modern.reads), "read_limit": maxMCPReads,
		"read_limit_per_session": maxMCPReadsPerSession, "reads_refused": m.refused.Load(),
		"reads_conflicted": m.conflicts.Load(), "reads_timed_out": m.timeout.Load(),
		"reads_disconnected": m.disconnected.Load(), "reads_cancelled": m.cancelled.Load(),
		"cancellations_ignored": m.ignored.Load(), "streams_started": m.streams.Load(),
		"streams_completed": m.completed.Load(), "streams_interrupted": m.interrupted.Load(),
		"progress_sent": m.progress.Load(),
	}
	sessions.modern.report(status)
	sessions.usage.report(status)
	return status
}

func isMCPRead(method string) bool {
	switch method {
	case "ping", "resources/list", "resources/templates/list", "resources/read", "prompts/list", "prompts/get":
		return true
	}
	return false
}

// Keep string and numeric IDs distinct. Only a digest is indexed, for the
// duration of this request. No server-side response cache or replay log.
func mcpIDKey(id any) [32]byte {
	b, _ := json.Marshal(id) // parseRPCID accepts only a bounded string or int64.
	return sha256.Sum256(b)
}

type mcpReadKey struct {
	session string
	id      [32]byte
}

type mcpRead struct {
	sessions       *mcpSessions
	key            mcpReadKey
	progressKey    [32]byte
	ctx, admission context.Context
	stop           context.CancelCauseFunc
	release        context.CancelFunc
	responding     bool // guarded by sessions.mu
}

func (sessions *mcpSessions) beginRead(ctx context.Context, now int64, session string, id, progress any) (*mcpRead, int) {
	key := mcpReadKey{session: session, id: mcpIDKey(id)}
	progressKey := mcpIDKey(progress)
	sessions.mu.Lock()
	defer sessions.mu.Unlock()
	if sessions.expires[session] <= now {
		return nil, http.StatusNotFound
	}
	count := 0
	for other, read := range sessions.reads {
		if other.session != session {
			continue
		}
		if other == key || progress != nil && progressKey == read.progressKey {
			sessions.metrics.conflicts.Add(1)
			return nil, http.StatusConflict
		}
		count++
	}
	if count >= maxMCPReadsPerSession || len(sessions.reads)+sessions.modern.reads >= maxMCPReads {
		sessions.metrics.refused.Add(1)
		return nil, http.StatusTooManyRequests
	}
	// A transport disconnect is not an MCP cancellation. Retain the deadline
	// and finish the bounded observation even if the client goes away.
	deadline := time.Now().Add(mcpReadTimeout)
	if original, ok := ctx.Deadline(); ok && original.Before(deadline) {
		deadline = original
	}
	admission, release := context.WithDeadline(context.WithoutCancel(ctx), deadline)
	work, stop := context.WithCancelCause(admission)
	read := &mcpRead{sessions: sessions, key: key, progressKey: progressKey, ctx: work, admission: admission, stop: stop, release: release}
	if sessions.reads == nil {
		sessions.reads = make(map[mcpReadKey]*mcpRead)
	}
	sessions.reads[key] = read
	return read, 0
}

func (read *mcpRead) close() {
	read.sessions.mu.Lock()
	delete(read.sessions.reads, read.key)
	read.sessions.mu.Unlock()
	read.release()
}

func (sessions *mcpSessions) cancelRead(session string, params json.RawMessage) {
	var p struct {
		mcpMeta
		RequestID json.RawMessage `json:"requestId"`
		Reason    json.RawMessage `json:"reason"`
	}
	if decodeParams(params, &p) && (len(p.Reason) == 0 || p.Reason[0] == '"') {
		if id, supplied, ok := parseRPCID(p.RequestID); supplied && ok {
			sessions.mu.Lock()
			defer sessions.mu.Unlock()
			read := sessions.reads[mcpReadKey{session: session, id: mcpIDKey(id)}]
			if read != nil && !read.responding && read.ctx.Err() == nil {
				read.stop(errMCPCancelled)
				sessions.metrics.cancelled.Add(1)
				return
			}
		}
	}
	// Missing, unknown, late and unsupported request IDs are indistinguishable.
	sessions.metrics.ignored.Add(1)
}

// Claim the final response atomically with respect to notification/DELETE.
// Cancellation cannot retract a response already handed to the HTTP writer.
func (read *mcpRead) checkpoint(now int64, final bool) error {
	sessions := read.sessions
	sessions.mu.Lock()
	defer sessions.mu.Unlock()
	if sessions.expires[read.key.session] <= now {
		read.stop(errMCPEnded)
	}
	if err := context.Cause(read.ctx); err != nil {
		return err
	}
	read.responding = final
	return nil
}

func (value *Runtime) readReady(read *mcpRead, w http.ResponseWriter, r *http.Request, final bool) bool {
	err := read.checkpoint(value.now().Unix(), final)
	switch {
	case errors.Is(err, errMCPCancelled), errors.Is(err, errMCPEnded):
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, context.DeadlineExceeded):
		read.sessions.metrics.timeout.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	case r.Context().Err() != nil:
		read.sessions.metrics.disconnected.Add(1)
	default:
		return true
	}
	return false
}
