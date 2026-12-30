package store

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

// Run the same benchmark against both versions. Separate the authority scan
// from the SQL selection so a fast index cannot mask verification regressions.
func BenchmarkAuditLookup(b *testing.B) {
	ctx := b.Context()
	s, err := Open(ctx, filepath.Join(b.TempDir(), "state", "audit.db"), strings.Repeat("b", 48))
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	if err = s.Write(ctx, func(tx *sql.Tx) error {
		for i := range 2048 {
			actor := "operator:other"
			if i%64 == 0 {
				actor = "operator:sample"
			}
			if err := s.Audit(WithActor(ctx, actor, "auditor", ""), tx, "example_read", map[string]any{"index": i, "label": "离线测试"}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		b.Fatal(err)
	}
	b.Run("verify", func(b *testing.B) {
		for b.Loop() {
			if ok, err := s.VerifyAudit(ctx); err != nil || !ok {
				b.Fatal("verification", err)
			}
		}
	})
	b.Run("filter", func(b *testing.B) {
		for b.Loop() {
			rows, err := s.DB.QueryContext(ctx, `SELECT id,created,action,detail,previous,hash FROM audit WHERE id<=? AND CASE WHEN json_valid(detail) THEN json_extract(detail,'$.actor') END=? ORDER BY id DESC LIMIT ?`, 2048, "operator:sample", 51)
			if err != nil {
				b.Fatal(err)
			}
			n := 0
			for rows.Next() {
				var id int64
				var at float64
				var action, detail, previous, hash string
				if err = rows.Scan(&id, &at, &action, &detail, &previous, &hash); err != nil {
					b.Fatal(err)
				}
				n++
			}
			if rows.Err() != nil || n != 32 {
				b.Fatal("filter", rows.Err(), n)
			}
		}
	})
	b.Run("page", func(b *testing.B) {
		for b.Loop() {
			p, err := s.AuditPage(ctx, AuditQuery{Actor: "operator:sample", Limit: 50})
			if err != nil || !p.Valid || len(p.Items) != 32 {
				b.Fatal("page", err)
			}
		}
	})
}
