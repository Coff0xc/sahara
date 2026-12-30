package operator

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
)

type registryQuery interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// The v1 account database is an independent authority. Reject unexpected
// DDL or triggers before using its account or audit records. Existing v1
// schema is preserved, including the two implicit primary-key indexes.
func verifyRegistryLayout(ctx context.Context, query registryQuery) error {
	for _, check := range []struct {
		statement string
		want      int
	}{{"PRAGMA user_version", 1}, {"PRAGMA trusted_schema", 0}} {
		var actual int
		if err := query.QueryRowContext(ctx, check.statement).Scan(&actual); err != nil {
			return err
		}
		if actual != check.want {
			return ErrIntegrity
		}
	}
	type key struct{ kind, name, table string }
	normalize := func(sql string) string {
		return strings.Join(strings.Fields(strings.ReplaceAll(sql, "IF NOT EXISTS ", "")), " ")
	}
	commands := strings.Split(strings.TrimSpace(schema), ";")
	expected := map[key]string{
		{"table", "operators", "operators"}:                                  normalize(commands[0]),
		{"table", "operator_changes", "operator_changes"}:                    normalize(commands[1]),
		{"index", "sqlite_autoindex_operators_1", "operators"}:               "",
		{"index", "sqlite_autoindex_operator_changes_1", "operator_changes"}: "",
	}
	rows, err := query.QueryContext(ctx, "SELECT type,name,tbl_name,COALESCE(sql,'') FROM sqlite_schema LIMIT 5")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var actual key
		var ddl string
		if err := rows.Scan(&actual.kind, &actual.name, &actual.table, &ddl); err != nil {
			return err
		}
		if want, found := expected[actual]; !found || normalize(ddl) != want {
			return ErrIntegrity
		}
		delete(expected, actual)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(expected) != 0 {
		return ErrIntegrity
	}
	return nil
}

func canonicalRegistryDigest(value string) bool {
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == 32 && hex.EncodeToString(decoded) == value
}

// A summary read must bind the authenticated current grant to the latest
// contiguous signed history. Individual authentication additionally rechecks
// the complete chain inside the same SQLite read snapshot.
func (r Registry) verifyGrantHead(ctx context.Context, tx *sql.Tx, a record) error {
	var count, first, last int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(MIN(revision),0),COALESCE(MAX(revision),0) FROM operator_changes WHERE id=?`, a.ID).Scan(&count, &first, &last); err != nil {
		return err
	}
	if count != a.Revision || first != 1 || last != a.Revision {
		return ErrIntegrity
	}
	var data, mac string
	if err := tx.QueryRowContext(ctx, "SELECT record,mac FROM operator_changes WHERE id=? AND revision=?", a.ID, a.Revision).Scan(&data, &mac); err != nil {
		return err
	}
	var change Change
	if len(data) > 1024 || !hmac.Equal([]byte(mac), []byte(r.sign("change", data))) || !hmac.Equal([]byte(mac), []byte(a.Head)) ||
		json.Unmarshal([]byte(data), &change) != nil || change.Account != a.Account || !validManagedChange(change) {
		return ErrIntegrity
	}
	if a.Revision == 1 {
		if change.Previous != "" {
			return ErrIntegrity
		}
		return nil
	}
	var priorData, priorMAC string
	if err := tx.QueryRowContext(ctx, "SELECT record,mac FROM operator_changes WHERE id=? AND revision=?", a.ID, a.Revision-1).Scan(&priorData, &priorMAC); err != nil {
		return err
	}
	var prior Change
	if len(priorData) > 1024 || !hmac.Equal([]byte(priorMAC), []byte(r.sign("change", priorData))) || !hmac.Equal([]byte(priorMAC), []byte(change.Previous)) ||
		json.Unmarshal([]byte(priorData), &prior) != nil || prior.ID != a.ID || prior.Revision != a.Revision-1 || !validManagedChange(prior) {
		return ErrIntegrity
	}
	return nil
}

func (r Registry) currentRecord(ctx context.Context, tx *sql.Tx, id string) (record, error) {
	a, err := r.decode(tx.QueryRowContext(ctx, selectRecords+" WHERE id=?", id))
	if errors.Is(err, sql.ErrNoRows) {
		var history bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM operator_changes WHERE id=?)", id).Scan(&history); err != nil {
			return record{}, err
		}
		if history {
			return record{}, ErrIntegrity
		}
		return a, sql.ErrNoRows
	}
	return a, err
}

func (r Registry) currentRecords(ctx context.Context, tx *sql.Tx) ([]record, error) {
	rows, err := tx.QueryContext(ctx, selectRecords+" ORDER BY id LIMIT ?", MaxUsers+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []record{}
	for rows.Next() {
		if len(result) >= MaxUsers {
			return nil, ErrLimit
		}
		a, err := r.decode(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, a)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	var orphan bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM operator_changes c WHERE NOT EXISTS(SELECT 1 FROM operators o WHERE o.id=c.id))`).Scan(&orphan); err != nil {
		return nil, err
	}
	if orphan {
		return nil, ErrIntegrity
	}
	for _, a := range result {
		if err := r.verifyGrantHead(ctx, tx, a); err != nil {
			return nil, err
		}
	}
	return result, nil
}
