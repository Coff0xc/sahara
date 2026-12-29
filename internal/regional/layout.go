package regional

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
)

// Remember the physical layout at bootstrap. This checksum is local to
// that database, separate from the portable logical event chain. On drift
// rebuild the disposable candidate instead of guessing a migration.
func schemaDigest(ctx context.Context, tx *sql.Tx, b Backend) (string, error) {
	q := `SELECT type,name,coalesce(replace(sql,'"' || tbl_name || '"',tbl_name),'')
 FROM sqlite_schema WHERE name NOT GLOB 'sqlite_*' ORDER BY type,name`
	if b == Postgres {
		q = `SELECT 'column',table_name,column_name||':'||ordinal_position::text||':'||data_type||':'||is_nullable||':'||coalesce(column_default,'')
 FROM information_schema.columns WHERE table_schema=current_schema()
 UNION ALL
 SELECT 'constraint',t.relname::text,pg_get_constraintdef(c.oid)
 FROM pg_constraint c JOIN pg_class t ON t.oid=c.conrelid
 JOIN pg_namespace n ON n.oid=t.relnamespace WHERE n.nspname=current_schema()
 ORDER BY 1,2,3`
	}
	rows, err := tx.QueryContext(ctx, q)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	h := sha256.New()
	enc := json.NewEncoder(h)
	for rows.Next() {
		var r [3]string
		if err = rows.Scan(&r[0], &r[1], &r[2]); err != nil {
			return "", err
		}
		if err = enc.Encode(r); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), rows.Err()
}
