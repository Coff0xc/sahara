package sensor

import "sync/atomic"

const (
	mcpReadOnlyPath       = "/mcp/readonly"
	mcpReadOnlyVersion    = "2026-07-28"
	maxModernFeedsPerPeer = 2
)

// Limit by a transient peer digest only for capacity. No identity, capability,
// session or cursor can be recovered from this table. Guarded by mcpSessions.mu.
type mcpModernUsage struct {
	reads, listening                                              int
	byPeer                                                        map[string]mcpModernCount
	accepted, rejected, acks, updates, completed, failed, refused atomic.Uint64
}

type mcpModernCount struct{ reads, listening int }

func (s *mcpSessions) reserveModern(peerRef string, listen bool) func() {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := &s.modern
	count := u.byPeer[peerRef]
	if listen {
		if s.feeds+u.listening >= maxMCPFeeds || count.listening >= maxModernFeedsPerPeer {
			u.refused.Add(1)
			return nil
		}
		u.listening++
		count.listening++
	} else {
		if len(s.reads)+u.reads >= maxMCPReads || count.reads >= maxMCPReadsPerSession {
			u.refused.Add(1)
			return nil
		}
		u.reads++
		count.reads++
	}
	if u.byPeer == nil {
		u.byPeer = make(map[string]mcpModernCount)
	}
	u.byPeer[peerRef] = count
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		current := u.byPeer[peerRef]
		if listen {
			u.listening--
			current.listening--
		} else {
			u.reads--
			current.reads--
		}
		if current == (mcpModernCount{}) {
			delete(u.byPeer, peerRef)
		} else {
			u.byPeer[peerRef] = current
		}
	}
}

func (u *mcpModernUsage) report(status map[string]uint64) {
	status["feeds_active"] += uint64(u.listening)
	status["readonly_reads_active"] = uint64(u.reads)
	status["readonly_feeds_active"] = uint64(u.listening)
	status["readonly_feeds_per_source"] = maxModernFeedsPerPeer
	status["readonly_accepted"] = u.accepted.Load()
	status["readonly_rejected"] = u.rejected.Load()
	status["readonly_refused"] = u.refused.Load()
	status["readonly_acknowledged"] = u.acks.Load()
	status["readonly_updates"] = u.updates.Load()
	status["readonly_completed"] = u.completed.Load()
	status["readonly_write_failures"] = u.failed.Load()
}
