package siemimport

import (
	"context"
	"database/sql"
	"encoding/hex"
	"strings"
	"time"
)

// VerifySnapshot validates an offline, read-only ledger without creating it,
// migrating it, or modifying any adjacent files. The expected table DDL is
// fixed for all supported versions.
func VerifySnapshot(ctx context.Context, db *sql.DB) error {
	var version int
	var integrity string
	if db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version) != nil || version < Version || version > supplementVersion ||
		db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity) != nil || integrity != "ok" {
		return ErrLedger
	}
	statements := schema
	if version >= ledgerVersion {
		statements += "\n" + retirementSchema
	}
	if version == supplementVersion {
		statements += "\n" + supplementSchema
	}
	expected := map[string]bool{}
	for _, statement := range strings.Split(statements, ";") {
		statement = strings.TrimSpace(statement)
		if strings.HasPrefix(statement, "CREATE TABLE ") {
			expected[statement] = true
		}
	}
	rows, err := db.QueryContext(ctx, "SELECT sql FROM sqlite_schema WHERE name NOT LIKE 'sqlite_%'")
	if err != nil {
		return ErrLedger
	}
	for rows.Next() {
		var ddl string
		if rows.Scan(&ddl) != nil || !expected[ddl] {
			rows.Close()
			return ErrLedger
		}
		delete(expected, ddl)
	}
	if rows.Err() != nil || rows.Close() != nil || len(expected) != 0 {
		return ErrLedger
	}
	rows, err = db.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return ErrLedger
	}
	violation := rows.Next()
	if rows.Err() != nil || rows.Close() != nil || violation {
		return ErrLedger
	}
	report, err := statusDB(ctx, db)
	if err != nil {
		return ErrLedger
	}
	for _, receipt := range report.Receipts {
		decoded, err := hex.DecodeString(receipt.SHA256)
		if err != nil || len(decoded) != 32 || strings.ToLower(receipt.SHA256) != receipt.SHA256 {
			return ErrLedger
		}
	}
	if version >= ledgerVersion {
		var collision int
		if db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM retired_records r JOIN records e ON r.source=e.source AND (r.sequence=e.sequence OR r.id=e.id))`).Scan(&collision) != nil || collision != 0 {
			return ErrLedger
		}
		rows, err := db.QueryContext(ctx, "SELECT id,retired_at FROM retired_records")
		if err != nil {
			return ErrLedger
		}
		defer rows.Close()
		for rows.Next() {
			var id, stamp string
			if rows.Scan(&id, &stamp) != nil || !validID(id) {
				return ErrLedger
			}
			if _, err := time.Parse(time.RFC3339Nano, stamp); err != nil {
				return ErrLedger
			}
		}
		if rows.Err() != nil {
			return ErrLedger
		}
	}
	return ctx.Err()
}
