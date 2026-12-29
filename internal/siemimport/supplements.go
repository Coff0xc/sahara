package siemimport

import (
	"context"
	"database/sql"
	"time"
)

// Only the first successful fill upgrades a ledger. A fill owns one
// contiguous interval in a single original batch, independently of retention.
const supplementVersion = 3
const supplementSchema = `CREATE TABLE supplements(
 source TEXT NOT NULL REFERENCES sources(id), first_seq INTEGER NOT NULL, through_seq INTEGER NOT NULL,
 parent_digest TEXT NOT NULL, digest TEXT NOT NULL, accepted_at TEXT NOT NULL,
 PRIMARY KEY(source,first_seq), UNIQUE(source,digest)
);
PRAGMA user_version=3;`

func hasSupplements(ctx context.Context, tx *sql.Tx) bool {
	var version int
	return tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version) == nil && version == supplementVersion
}

func receiptScope(ctx context.Context, tx *sql.Tx, table string, r Receipt) string {
	scope := "source=? AND sequence BETWEEN ? AND ?"
	if r.Parent == "" && hasSupplements(ctx, tx) {
		scope += " AND NOT EXISTS (SELECT 1 FROM supplements x WHERE x.source=" + table + ".source AND " + table + ".sequence BETWEEN x.first_seq AND x.through_seq)"
	}
	return scope
}

func supplements(ctx context.Context, tx *sql.Tx, s *Source) ([]Receipt, error) {
	rows, err := tx.QueryContext(ctx, `SELECT x.first_seq,x.through_seq,x.parent_digest,x.digest,x.accepted_at,b.digest
        FROM supplements x LEFT JOIN batches b ON b.source=x.source AND x.first_seq>=b.first_seq AND x.through_seq<=b.through_seq
        WHERE x.source=? ORDER BY x.first_seq`, s.ID)
	if err != nil {
		return nil, ErrLedger
	}
	defer rows.Close()
	var out []Receipt
	var end int64
	for rows.Next() {
		var stamp, original string
		r := Receipt{Version: Version, Source: s.ID, Authorization: s.Authorization}
		if rows.Scan(&r.First, &r.Through, &r.Parent, &r.SHA256, &stamp, &original) != nil || len(original) != 64 || r.Parent != original ||
			r.First <= end || r.Through < r.First || r.Through > s.Through || r.Through-r.First >= maxRecords {
			return nil, ErrLedger
		}
		r.Accepted = int(r.Through - r.First + 1)
		r.AcceptedAt, err = time.Parse(time.RFC3339Nano, stamp)
		if err != nil {
			return nil, ErrLedger
		}
		end = r.Through
		out = append(out, r)
	}
	if rows.Err() != nil {
		return nil, ErrLedger
	}
	return out, nil
}
