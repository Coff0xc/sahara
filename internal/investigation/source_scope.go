package investigation

import (
	"context"
	"database/sql"
	"errors"

	"github.com/Coff0xc/sahara/internal/nodes"
	"github.com/Coff0xc/sahara/internal/privacy"
	"github.com/Coff0xc/sahara/internal/store"
)

var ErrSharedSource = errors.New("shared source requires review")

// Use the same anonymous references as control ingestion, including historical
// evidence. Never open sealed evidence or retain the site's privacy key here.
func NewWithSourceGuard(db *store.Store, registry *nodes.Registry, key string) *Investigation {
	v := New(db, registry)
	v.loopbackRefs = make(map[string]bool)
	for _, addr := range []string{"127.0.0.1", "::1", "::ffff:127.0.0.1"} {
		v.loopbackRefs[privacy.Digest(key, "source-v1:"+addr, 32)] = true
		// Legacy sensors can share the center's key and omit sealed evidence.
		v.loopbackRefs[privacy.Digest(key, addr, 24)] = true
	}
	return v
}

func sessionSources(ctx context.Context, tx *sql.Tx, id string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT e.source_ref FROM event_evidence e JOIN events v ON
		v.id=e.event_id WHERE v.session_id=? AND e.source_ref!='' ORDER BY e.source_ref`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sources := []string{}
	for rows.Next() {
		var ref string
		if err := rows.Scan(&ref); err != nil {
			return nil, err
		}
		sources = append(sources, ref)
	}
	return sources, rows.Err()
}

func (v *Investigation) sourceScope(ctx context.Context, tx *sql.Tx, sensor, peer string, sources []string) (string, error) {
	if v.loopbackRefs[peer] {
		return "loopback", nil
	}
	for _, ref := range sources {
		if v.loopbackRefs[ref] {
			return "loopback", nil
		}
	}
	if len(sources) > 1 {
		return "multiple", nil
	}
	// Bound work using sessions_recent, even without evidence. Concentration
	// is a review signal, never a claim about NAT or an operator's identity.
	var n int
	err := tx.QueryRowContext(ctx, `SELECT count(*) FROM (
		SELECT sensor_id,peer_ref FROM sessions ORDER BY last_seen DESC LIMIT 128
	) WHERE sensor_id=? AND peer_ref=?`, sensor, peer).Scan(&n)
	if err != nil {
		return "", err
	}
	if n >= 20 {
		return "concentrated", nil
	}
	return "", nil
}
