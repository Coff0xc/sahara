package siemimport

import (
	"context"
	"database/sql"
	"time"
)

type RetentionResult struct {
	Cutoff  time.Time `json:"accepted_before"`
	Batches int       `json:"batches_pruned"`
	Records int       `json:"records_pruned"`
}

// Prune removes complete expired batches only after validating the original
// normalized digest. Identity and sequence tombstones keep references and
// duplicates meaningful. prepare may durably audit the intended mutation
// before the independent ledger transaction is committed.
func Prune(ctx context.Context, dir string, now time.Time, days int, prepare func(RetentionResult) error) (RetentionResult, error) {
	out := RetentionResult{Cutoff: now.UTC().AddDate(0, 0, -days)}
	if days < 1 || days > 365 {
		return out, ErrInput
	}
	ok, err := Exists(dir)
	if err != nil || !ok {
		return out, err
	}
	db, err := open(ctx, dir, true)
	if err != nil {
		return out, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return out, ErrLedger
	}
	defer tx.Rollback()
	ledger := "SELECT *, '' AS parent FROM batches"
	filter := ""
	if hasSupplements(ctx, tx) {
		ledger += " UNION ALL SELECT source,first_seq,through_seq,through_seq-first_seq+1,digest,accepted_at,parent_digest FROM supplements"
		filter = " AND (b.parent!='' OR NOT EXISTS (SELECT 1 FROM supplements x WHERE x.source=r.source AND r.sequence BETWEEN x.first_seq AND x.through_seq))"
	}
	rows, err := tx.QueryContext(ctx, `SELECT b.source,s.authorization,b.first_seq,b.through_seq,b.accepted,b.digest,b.parent
        FROM (`+ledger+`) b JOIN sources s ON s.id=b.source
        WHERE julianday(b.accepted_at)<julianday(?) AND EXISTS(
          SELECT 1 FROM records r WHERE r.source=b.source AND r.sequence BETWEEN b.first_seq AND b.through_seq`+filter+`
        ) ORDER BY b.accepted_at,b.source,b.first_seq LIMIT 10`, out.Cutoff.Format(time.RFC3339Nano))
	if err != nil {
		return out, ErrLedger
	}
	var batches []Receipt
	for rows.Next() {
		r := Receipt{Version: Version}
		if rows.Scan(&r.Source, &r.Authorization, &r.First, &r.Through, &r.Accepted, &r.SHA256, &r.Parent) != nil {
			rows.Close()
			return out, ErrLedger
		}
		batches = append(batches, r)
	}
	if rows.Err() != nil || rows.Close() != nil {
		return out, ErrLedger
	}
	for _, r := range batches {
		if err := pruneBatch(ctx, tx, r, now); err != nil {
			return out, err
		}
		out.Batches++
		out.Records += r.Accepted
	}
	if out.Records > 0 && prepare != nil {
		if err := prepare(out); err != nil {
			return out, err
		}
	}
	if tx.Commit() != nil {
		return out, ErrLedger
	}
	return out, nil
}

func pruneBatch(ctx context.Context, tx *sql.Tx, r Receipt, now time.Time) error {
	b, err := batchRecords(ctx, tx, r)
	if err != nil || len(b.Events) != r.Accepted || !digestMatches(b, r.SHA256) {
		return ErrLedger
	}
	scope := receiptScope(ctx, tx, "records", r)
	if _, err := tx.ExecContext(ctx, `INSERT INTO retired_records(source,sequence,id,retired_at)
        SELECT source,sequence,id,? FROM records WHERE `+scope,
		now.UTC().Format(time.RFC3339Nano), r.Source, r.First, r.Through); err != nil {
		return ErrLedger
	}
	result, err := tx.ExecContext(ctx, "DELETE FROM records WHERE "+scope, r.Source, r.First, r.Through)
	if err != nil {
		return ErrLedger
	}
	n, err := result.RowsAffected()
	if err != nil || n != int64(r.Accepted) {
		return ErrLedger
	}
	return nil
}
