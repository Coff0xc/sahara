package sensor

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Coff0xc/sahara/internal/simflow"
)

// GET is a bounded notification channel, never a response channel. There is
// one stream per session and at most one coalesced update to recover. No
// client-supplied URI, RPC content, transport headers or message queue is kept.
const (
	maxMCPFeeds       = 8
	mcpFeedLifetime   = 7 * time.Second
	mcpFeedWriteLimit = time.Second
	mcpFeedPoll       = 200 * time.Millisecond
	mcpFeedHeartbeat  = 2 * time.Second
)

type mcpSelection uint8

const (
	mcpWatchRelease mcpSelection = 1 << iota
	mcpWatchReview
	mcpWatchBuild
)

type mcpWatch struct {
	ready             bool
	orders            *simflow.Book
	selected          mcpSelection
	window            int64
	current, previous string
	cancel            context.CancelFunc
}

type mcpFeedMetrics struct {
	started, refused, conflicts, resumed, updates, replayed, failed atomic.Uint64
}

func (value *Runtime) mcpSelection(raw json.RawMessage) (mcpSelection, string, int, string) {
	var params readResourceParams
	if !decodeParams(raw, &params) || params.URI == "" {
		return 0, "", -32602, "Invalid resource parameters"
	}
	return value.mcpKnownResource(params.URI)
}

func (value *Runtime) mcpKnownResource(uri string) (mcpSelection, string, int, string) {
	switch uri {
	case mcpReleaseURI:
		return mcpWatchRelease, "current_release", 0, ""
	case mcpReviewURI:
		return mcpWatchReview, "review_checklist", 0, ""
	case mcpBuildPrefix + value.Persona.Build:
		return mcpWatchBuild, "build_record", 0, ""
	default:
		return 0, "", -32002, "Resource not found"
	}
}

// Apply a change only after the request has passed observation admission and
// policy checks. Repeated subscribes must not consume a pending notification.
func (sessions *mcpSessions) configureWatch(key string, now int64, method string, selection mcpSelection) int {
	sessions.mu.Lock()
	defer sessions.mu.Unlock()
	w := sessions.watches[key]
	if w == nil || sessions.expires[key] <= now {
		return http.StatusNotFound
	}
	if method == "notifications/initialized" {
		w.ready = true
		return 0
	}
	if !w.ready {
		return http.StatusBadRequest
	}
	if method == "resources/subscribe" {
		if selection == mcpWatchRelease && w.selected&selection == 0 {
			w.window = now / 60
		}
		w.selected |= selection
	} else {
		w.selected &^= selection
		if selection == mcpWatchRelease {
			// Retire any unacknowledged hint on unsubscribe.
			w.previous = ""
		}
	}
	return 0
}

type mcpFeed struct {
	sessions *mcpSessions
	key      string
	watch    *mcpWatch
	ctx      context.Context
	cancel   context.CancelFunc
}

// A transport may arrive concurrently with notifications/initialized. It can
// receive a primer but no resource hint until the session is ready and a
// successful subscription has been recorded.
func (sessions *mcpSessions) reserveFeed(ctx context.Context, key, last string, now int64) (*mcpFeed, int) {
	sessions.mu.Lock()
	defer sessions.mu.Unlock()
	w := sessions.watches[key]
	switch {
	case w == nil || sessions.expires[key] <= now:
		return nil, http.StatusNotFound
	case w.cancel != nil || last != "" && last != w.current && last != w.previous:
		sessions.feedStats.conflicts.Add(1)
		return nil, http.StatusConflict
	case sessions.feeds+sessions.modern.listening >= maxMCPFeeds:
		sessions.feedStats.refused.Add(1)
		return nil, http.StatusTooManyRequests
	}
	ctx, cancel := context.WithTimeout(ctx, mcpFeedLifetime)
	w.cancel = cancel
	sessions.feeds++
	return &mcpFeed{sessions, key, w, ctx, cancel}, 0
}

func (feed *mcpFeed) close() {
	feed.cancel()
	s := feed.sessions
	s.mu.Lock()
	defer s.mu.Unlock()
	feed.watch.cancel = nil
	s.feeds--
}

func newMCPCursor() string {
	var id [16]byte
	rand.Read(id[:])
	return hex.EncodeToString(id[:])
}

// The primer belongs only to this GET stream. An explicit new stream without
// Last-Event-ID abandons the old cursor pair. Never reuse a POST response ID.
func (feed *mcpFeed) primer(last string) (string, bool) {
	s := feed.sessions
	s.mu.Lock()
	defer s.mu.Unlock()
	w := feed.watch
	if last == "" {
		w.current, w.previous = newMCPCursor(), ""
		return "retry: 1000\nid: " + w.current + "\ndata:\n\n", true
	}
	if last != w.current && last != w.previous {
		// An unsubscribe may have retired the preceding cursor during admission.
		s.feedStats.conflicts.Add(1)
		return "", false
	}
	s.feedStats.resumed.Add(1)
	// Echo only the validated cursor for the same logical stream. A client
	// can resume again even if this connection carries no further changes.
	return "retry: 1000\nid: " + last + "\ndata:\n\n", true
}

// Reserve a hint atomically with respect to unsubscribe. The cursor pair
// survives an ambiguous network write. Reconnecting with the prior ID may
// replay that one hint; changes while disconnected coalesce to the latest
// readable release. The checklist and individual build records are immutable.
func (feed *mcpFeed) next(now int64, last string) (id string, replay bool) {
	s := feed.sessions
	s.mu.Lock()
	defer s.mu.Unlock()
	w := feed.watch
	if feed.ctx.Err() != nil || s.expires[feed.key] <= now || w.selected&mcpWatchRelease == 0 {
		return "", false
	}
	if last != "" && last == w.previous {
		if now/60 == w.window {
			return w.current, true
		}
		// Replace the missed hint and preserve the reconnecting client's ID.
		w.current = last
	}
	if now/60 == w.window {
		return "", false
	}
	w.previous, w.current, w.window = w.current, newMCPCursor(), now/60
	return w.current, false
}

func (value *Runtime) feedStatus(feed *mcpFeed, peerRef string) int {
	if value.BlockedRef(peerRef) {
		return http.StatusForbidden
	}
	if value.Paused() {
		return http.StatusServiceUnavailable
	}
	feed.sessions.mu.Lock()
	defer feed.sessions.mu.Unlock()
	remaining := feed.sessions.expires[feed.key] - value.now().Unix()
	if remaining <= 0 || remaining > MCPSessionSeconds || feed.ctx.Err() != nil {
		return http.StatusNotFound
	}
	return 0
}

// Use the same bounded socket policy on both notification transports.
func mcpEventWriter(w http.ResponseWriter, r *http.Request, ctx context.Context, failed *atomic.Uint64, ready func() bool) func(string) bool {
	controller := http.NewResponseController(w)
	deadline, _ := ctx.Deadline()
	// Leave room for net/http to finish the response after normal rotation.
	idleDeadline := deadline.Add(mcpFeedWriteLimit)
	if outer, ok := r.Context().Deadline(); ok && outer.Before(idleDeadline) {
		idleDeadline = outer
	}
	if err := controller.SetWriteDeadline(idleDeadline); err != nil {
		// Never downgrade to an unbounded writer (including middleware that
		// cannot expose the underlying connection).
		failed.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
		return nil
	}
	return func(frame string) bool {
		if ctx.Err() != nil || !ready() {
			return false
		}
		until := time.Now().Add(mcpFeedWriteLimit)
		if deadline.Before(until) {
			until = deadline
		}
		if controller.SetWriteDeadline(until) != nil {
			failed.Add(1)
			return false
		}
		if n, err := w.Write([]byte(frame)); err != nil || n != len(frame) || controller.Flush() != nil || controller.SetWriteDeadline(idleDeadline) != nil {
			failed.Add(1)
			return false
		}
		return true
	}
}

func (value *Runtime) serveMCPFeed(w http.ResponseWriter, r *http.Request, raw []byte, peer, peerRef, session string) {
	w.Header().Add("Vary", "Accept")
	if session == "" || len(raw) != 0 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if !value.validMCPSession(session, peerRef) {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	_, q := mcpQualityValues(strings.Join(r.Header.Values("Accept"), ","))
	if q <= 0 {
		w.WriteHeader(http.StatusNotAcceptable)
		return
	}
	last := r.Header.Get("Last-Event-ID")
	if ids := r.Header.Values("Last-Event-ID"); len(ids) > 1 || len(ids) == 1 && !receiptPattern.MatchString(last) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	key := value.mcpSessionKey(session)
	feed, status := value.mcpSessions.reserveFeed(r.Context(), key, last, value.now().Unix())
	if status != 0 {
		if status == http.StatusTooManyRequests {
			w.Header().Set("Retry-After", "1")
		}
		w.WriteHeader(status)
		return
	}
	defer feed.close()
	observation := value.Observation(peer, key, "http", "unknown", nil, "GET", "")
	observation.Respond = false
	record, err := value.RecordWithStatus(feed.ctx, peer, observation, "GET /mcp", "", nil)
	value.mcpSessions.usage.admission(record)
	if err != nil {
		value.recordFailure(err)
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	if status := value.feedStatus(feed, peerRef); status != 0 {
		w.WriteHeader(status)
		return
	}
	m := &feed.sessions.feedStats
	write := mcpEventWriter(w, r, feed.ctx, &m.failed, func() bool { return value.feedStatus(feed, peerRef) == 0 })
	if write == nil {
		return
	}
	first, ok := feed.primer(last)
	if !ok {
		w.WriteHeader(http.StatusConflict)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	m.started.Add(1)
	if !write(first) {
		return
	}
	ticker := time.NewTicker(mcpFeedPoll)
	defer ticker.Stop()
	heartbeat := time.Now().Add(mcpFeedHeartbeat)
	for {
		if value.feedStatus(feed, peerRef) != 0 {
			return
		}
		id, replay := feed.next(value.now().Unix(), last)
		last = ""
		if id != "" {
			if !write("id: " + id + "\nevent: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/resources/updated\",\"params\":{\"uri\":\"" + mcpReleaseURI + "\"}}\n\n") {
				return
			}
			m.updates.Add(1)
			if replay {
				m.replayed.Add(1)
			}
		}
		if !time.Now().Before(heartbeat) {
			if !write(": keepalive\n\n") {
				return
			}
			heartbeat = time.Now().Add(mcpFeedHeartbeat)
		}
		select {
		case <-feed.ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
