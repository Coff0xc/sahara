package sensor

import (
	"net/http"
	"sync"

	"github.com/Coff0xc/sahara/internal/privacy"
)

// A live session requires both a valid signed ID and a matching entry in
// this process. The session ID itself is never retained. A restart invalidates
// all IDs and all per-session subscriptions and notification cursors.
const (
	maxMCPSessions        = 8192
	maxMCPSessionsPerPeer = 1024
)

type mcpSessions struct {
	mu        sync.Mutex
	expires   map[string]int64
	lastSweep int64
	reads     map[mcpReadKey]*mcpRead
	metrics   mcpReadMetrics
	watches   map[string]*mcpWatch
	feeds     int
	feedStats mcpFeedMetrics
	modern    mcpModernUsage
	usage     mcpOperationUsage

	peers         map[string]string
	peerCounts    map[string]int
	globalRefused uint64
	peerRefused   uint64
}

func (value *Runtime) mcpSessionKey(session string) string {
	return privacy.Digest(value.Config.PrivacyKey, "mcp-interaction-v1:"+session, 64)
}

func (sessions *mcpSessions) add(key, peer string, now, expiry int64) bool {
	if expiry <= now || expiry-now > MCPSessionSeconds {
		return false
	}
	sessions.mu.Lock()
	defer sessions.mu.Unlock()
	if sessions.expires == nil {
		sessions.expires = make(map[string]int64)
		sessions.watches = make(map[string]*mcpWatch)
		sessions.peers = make(map[string]string)
		sessions.peerCounts = make(map[string]int)
	}
	// Sweep lazily. Under load a full table gets at most one scan per
	// second. Never evict a valid session to make room for a new one.
	full := len(sessions.expires) >= maxMCPSessions || sessions.peerCounts[peer] >= maxMCPSessionsPerPeer
	if now-sessions.lastSweep >= 60 || (full && now != sessions.lastSweep) {
		for id, expires := range sessions.expires {
			if expires <= now {
				sessions.removeLocked(id)
			}
		}
		sessions.lastSweep = now
	}
	if len(sessions.expires) >= maxMCPSessions {
		sessions.globalRefused++
		return false
	}
	if sessions.peerCounts[peer] >= maxMCPSessionsPerPeer {
		sessions.peerRefused++
		return false
	}
	if _, exists := sessions.expires[key]; exists {
		return false
	}
	sessions.expires[key] = expiry
	sessions.watches[key] = &mcpWatch{}
	sessions.peers[key] = peer
	sessions.peerCounts[peer]++
	return true
}

// capacityStatus is exposed only by the direct local health endpoint.
// Keep identifiers private and leave the strict v1 heartbeat schema intact.
func (sessions *mcpSessions) capacityStatus(now int64) map[string]uint64 {
	sessions.mu.Lock()
	defer sessions.mu.Unlock()
	var active, maxPerSource uint64
	counts := make(map[string]uint64)
	for id, expiry := range sessions.expires {
		if expiry > now {
			active++
			peer := sessions.peers[id]
			counts[peer]++
			maxPerSource = max(maxPerSource, counts[peer])
		}
	}
	return map[string]uint64{
		"active": active, "limit": maxMCPSessions,
		"max_active_per_source": maxPerSource, "limit_per_source": maxMCPSessionsPerPeer,
		"global_refused": sessions.globalRefused, "source_refused": sessions.peerRefused,
	}
}

func (sessions *mcpSessions) active(key string, expiry int64) bool {
	sessions.mu.Lock()
	defer sessions.mu.Unlock()
	return sessions.expires[key] == expiry
}

func (sessions *mcpSessions) remove(key string) bool {
	sessions.mu.Lock()
	defer sessions.mu.Unlock()
	if _, found := sessions.expires[key]; !found {
		return false
	}
	sessions.removeLocked(key)
	return true
}

func (sessions *mcpSessions) removeLocked(key string) {
	delete(sessions.expires, key)
	if peer, exists := sessions.peers[key]; exists {
		delete(sessions.peers, key)
		sessions.peerCounts[peer]--
		if sessions.peerCounts[peer] == 0 {
			delete(sessions.peerCounts, peer)
		}
	}
	if watch := sessions.watches[key]; watch != nil && watch.cancel != nil {
		watch.cancel()
	}
	delete(sessions.watches, key)
	for id, read := range sessions.reads {
		if id.session == key && !read.responding {
			read.stop(errMCPEnded)
		}
	}
}

func (value *Runtime) endMCPSession(writer http.ResponseWriter, request *http.Request, raw []byte, peer, peerRef, session string) {
	if session == "" || len(raw) != 0 {
		writer.WriteHeader(http.StatusBadRequest)
		return
	}
	if !value.validMCPSession(session, peerRef) {
		writer.WriteHeader(http.StatusNotFound)
		return
	}
	key := value.mcpSessionKey(session)
	if !value.mcpSessions.remove(key) {
		writer.WriteHeader(http.StatusNotFound)
		return
	}
	// Revoke before delivery. A center outage must not bring a terminated
	// session back to life. OTHER preserves the existing HTTP event schema.
	observation := value.Observation(peer, key, "http", "unknown", nil, "OTHER", "")
	observation.Respond = false
	record, err := value.RecordWithStatus(request.Context(), peer, observation, "DELETE /mcp", "", nil)
	value.mcpSessions.usage.admission(record)
	if err != nil {
		value.recordFailure(err)
		writer.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	writer.WriteHeader(http.StatusNoContent)
}
