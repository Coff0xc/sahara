package simflow

import (
	"context"
	"sync"
	"time"
)

// LedgerHealth is advisory. It never authenticates a workspace, exposes
// connection details, or substitutes for the capacity check on allocation.
type LedgerHealth struct {
	Backend  string `json:"backend"`
	State    string `json:"state"`
	TTLHours int    `json:"ttl_hours"`
}

type ledgerHealthCache struct {
	mu    sync.Mutex
	until time.Time
	value LedgerHealth
}

// Health coalesces concurrent list requests and caches only a coarse
// availability indication. Disabled ledgers do not advertise persistence.
func (l *Ledger) Health() *LedgerHealth {
	if l == nil {
		return nil
	}
	h := &l.health
	h.mu.Lock()
	defer h.mu.Unlock()
	if time.Now().Before(h.until) {
		cached := h.value
		return &cached
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	result := LedgerHealth{Backend: "sqlite", State: "unavailable", TTLHours: int(ledgerTTL / time.Hour)}
	var n int
	var writable bool
	var err error
	if l.postgres {
		result.Backend = "postgres"
		err = l.db.QueryRowContext(ctx, `SELECT count(*),
            NOT pg_is_in_recovery() AND current_setting('transaction_read_only')='off'
            AND has_table_privilege('workspaces_v1','INSERT')
            AND has_table_privilege('workspaces_v1','UPDATE')
            AND has_table_privilege('workspaces_v1','DELETE')
            FROM workspaces_v1 WHERE expires>clock_timestamp()`).Scan(&n, &writable)
	} else {
		err = l.db.QueryRowContext(ctx, "SELECT count(*), (SELECT query_only=0 FROM pragma_query_only) FROM workspaces WHERE expires>?", l.now().UnixMilli()).Scan(&n, &writable)
	}
	if err == nil && writable {
		result.State = "ready"
		if n >= maxSessions {
			result.State = "full"
		}
	}
	h.value, h.until = result, time.Now().Add(5*time.Second)
	return &result
}
