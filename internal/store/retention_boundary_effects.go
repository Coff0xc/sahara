package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// All queries in this file project existing keys. The known foreign-key
// relationships are independently checked against the captured schema.
func expandRetentionBoundary(ctx context.Context, tx *sql.Tx, tables map[string]bool, scope boundaryRows) error {
	return expandRetentionBoundaryWithin(ctx, tx, tables, scope, maxRetentionBoundaryRows)
}

func expandRetentionBoundaryWithin(ctx context.Context, tx *sql.Tx, tables map[string]bool, scope boundaryRows, limit int) error {
	if scope.count() > limit {
		return errRetentionSelectionLimit
	}
	for _, l := range retentionBoundaryLinks {
		if len(scope[l.parent]) == 0 || !tables[l.child] {
			continue
		}
		encoded, err := boundaryKeyJSON(scope[l.parent])
		if err != nil {
			return err
		}
		from, to := strings.Split(l.from, ","), strings.Split(l.to, ",")
		joins := make([]string, 0, len(from))
		for i, col := range from {
			joins = append(joins, "c."+ident(col)+"=p."+ident(to[i]))
		}
		keys, err := queryBoundaryKeysWithin(ctx, tx, limit, "SELECT "+boundaryKey(l.child, "c.")+" FROM "+ident(l.child)+" c JOIN "+ident(l.parent)+" p ON "+strings.Join(joins, " AND ")+
			" WHERE "+boundaryKey(l.parent, "p.")+" IN (SELECT value FROM json_each(?))", encoded)
		if err != nil {
			return err
		}
		if l.prior {
			for key := range keys {
				if !scope[l.child][key] {
					return fmt.Errorf("%w: parent has a retained child (%s)", ErrRetentionBoundary, l.child)
				}
			}
			continue
		}
		if err := scope.addWithin(l.child, keys, limit); err != nil {
			return err
		}
	}
	if err := addBoundaryOffsets(ctx, tx, scope, "events", "interaction", "", limit); err != nil {
		return err
	}
	if err := addBoundaryOffsets(ctx, tx, scope, "ssh_lifecycle", "ssh_closed", " AND p.stage='closed'", limit); err != nil {
		return err
	}
	if err := addBoundaryCounterDeletes(ctx, tx, scope, "events", "center_event_hours", "json_array(CAST(p.created/3600 AS INTEGER)*3600)", limit); err != nil {
		return err
	}
	for _, group := range []struct{ kind, column string }{{"classification", "classification"}, {"state", "state"}, {"protocol", "transport"}, {"sensor", "sensor_id"}} {
		if err := addBoundaryCounterDeletes(ctx, tx, scope, "sessions", "center_counts", "json_array('"+group.kind+"',p."+ident(group.column)+")", limit); err != nil {
			return err
		}
	}
	return addBoundaryCredentialGaps(ctx, tx, scope, limit)
}

func addBoundaryOffsets(ctx context.Context, tx *sql.Tx, scope boundaryRows, parent, kind, filter string, limit int) error {
	if len(scope[parent]) == 0 {
		return nil
	}
	encoded, err := boundaryKeyJSON(scope[parent])
	if err != nil {
		return err
	}
	predicate := boundaryKey(parent, "p.") + " IN (SELECT value FROM json_each(?))" + filter
	keys, err := queryBoundaryKeysWithin(ctx, tx, limit, "SELECT json_array(o.sequence) FROM siem_offsets o JOIN "+ident(parent)+" p ON p.id=o.source_id WHERE o.kind=? AND "+predicate, kind, encoded)
	if err != nil {
		return err
	}
	var want int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+ident(parent)+" p WHERE "+predicate, encoded).Scan(&want); err != nil || len(keys) != want {
		return fmt.Errorf("%w: SIEM projection missing", ErrRetentionBoundary)
	}
	return scope.addWithin("siem_offsets", keys, limit)
}

// The known deletion triggers remove a derived counter row only once its
// total reaches zero. Verify the stored value against the complete group
// before attributing the pre-existing counter row to the deletion scope.
func addBoundaryCounterDeletes(ctx context.Context, tx *sql.Tx, scope boundaryRows, parent, counter, group string, limit int) error {
	if len(scope[parent]) == 0 {
		return nil
	}
	encoded, err := boundaryKeyJSON(scope[parent])
	if err != nil {
		return err
	}
	query := `WITH picked AS (
 SELECT ` + group + ` AS k, COUNT(*) AS n FROM ` + ident(parent) + ` p
 WHERE ` + boundaryKey(parent, "p.") + ` IN (SELECT value FROM json_each(?)) GROUP BY k),
 actual AS (SELECT ` + group + ` AS k, COUNT(*) AS n FROM ` + ident(parent) + ` p
 WHERE ` + group + ` IN (SELECT k FROM picked) GROUP BY k)
 SELECT picked.k,picked.n,actual.n,c.total FROM picked JOIN actual USING(k)
 LEFT JOIN ` + ident(counter) + ` c ON ` + boundaryKey(counter, "c.") + `=picked.k`
	rows, err := tx.QueryContext(ctx, query, encoded)
	if err != nil {
		return err
	}
	defer rows.Close()
	keys := map[string]bool{}
	for rows.Next() {
		var key string
		var removed, actual int64
		var total sql.NullInt64
		if err := rows.Scan(&key, &removed, &actual, &total); err != nil {
			return err
		}
		if !total.Valid || total.Int64 != actual || removed > actual {
			return fmt.Errorf("%w: counter differs from retained rows (%s)", ErrRetentionBoundary, counter)
		}
		if removed == actual {
			keys[key] = true
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return scope.addWithin(counter, keys, limit)
}

func addBoundaryCredentialGaps(ctx context.Context, tx *sql.Tx, scope boundaryRows, limit int) error {
	if len(scope["credential_links"]) == 0 {
		return nil
	}
	encoded, err := boundaryKeyJSON(scope["credential_links"])
	if err != nil {
		return err
	}
	// credential_removed can also insert a temporary gap during a multi-row
	// deletion. The proof counts only rows that existed in this snapshot.
	keys, err := queryBoundaryKeysWithin(ctx, tx, limit, `WITH picked AS (
 SELECT credential_id,COUNT(*) AS n FROM credential_links
 WHERE `+boundaryKey("credential_links", "")+` IN (SELECT value FROM json_each(?)) GROUP BY credential_id)
 SELECT json_array(g.credential_id) FROM picked p JOIN credential_gaps g USING(credential_id)
 WHERE p.n=(SELECT COUNT(*) FROM credential_links r WHERE r.credential_id=p.credential_id)`, encoded)
	if err != nil {
		return err
	}
	return scope.addWithin("credential_gaps", keys, limit)
}
