package store

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
)

var ErrAuditFilter = errors.New("invalid audit query")
var auditActorName = regexp.MustCompile("^(legacy:(admin|approver)|(operator|service):[a-z][a-z0-9-]{0,31})$")
var auditActionName = regexp.MustCompile("^[a-z][a-z0-9_]{0,79}$")

type AuditQuery struct {
	Before              int64
	Limit               int
	Actor, Action, Node string
	From, Until         int64
}

func (q AuditQuery) Valid() bool {
	return q.Limit >= 1 && q.Limit <= 100 && q.Before >= 0 && q.From >= 0 && q.Until >= 0 && q.From < 253402300800 && q.Until < 253402300800 &&
		(q.Until == 0 || q.From < q.Until) &&
		(q.Actor == "" || auditActorName.MatchString(q.Actor)) && (q.Action == "" || auditActionName.MatchString(q.Action)) && (q.Node == "" || searchNode.MatchString(q.Node))
}

type AuditPage struct {
	Valid      bool             `json:"valid"`
	Items      []map[string]any `json:"items"`
	HeadID     int64            `json:"head_id"`
	HeadHash   string           `json:"head_hash"`
	NextBefore int64            `json:"next_before,omitempty"`
}

// AuditPage verifies the complete chain and reads the requested rows from
// one snapshot. New writes cannot be presented as part of a verified page.
func (s *Store) AuditPage(ctx context.Context, q AuditQuery) (AuditPage, error) {
	page := AuditPage{Items: []map[string]any{}}
	if !q.Valid() {
		return page, ErrAuditFilter
	}
	err := s.Read(ctx, func(tx *sql.Tx) error {
		valid, err := s.verifyAudit(ctx, tx)
		if err != nil {
			return err
		}
		page.Valid = valid
		err = tx.QueryRowContext(ctx, "SELECT id, hash FROM audit ORDER BY id DESC LIMIT 1").Scan(&page.HeadID, &page.HeadHash)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		query := "SELECT id,created,action,detail,previous,hash FROM audit WHERE id<=?"
		args := []any{page.HeadID}
		if q.Before != 0 {
			query += " AND id<?"
			args = append(args, q.Before)
		}
		if q.Actor != "" {
			query += ` AND CASE WHEN json_valid(detail) THEN json_extract(detail,'$.actor') END=?`
			args = append(args, q.Actor)
		}
		if q.Node != "" {
			query += ` AND CASE WHEN json_valid(detail) THEN json_extract(detail,'$.node_id') END=?`
			args = append(args, q.Node)
		}
		if q.Action != "" {
			query += " AND action=?"
			args = append(args, q.Action)
		}
		if q.From != 0 {
			query += " AND created>=?"
			args = append(args, q.From)
		}
		if q.Until != 0 {
			query += " AND created<?"
			args = append(args, q.Until)
		}
		rows, err := tx.QueryContext(ctx, query+" ORDER BY id DESC LIMIT ?", append(args, q.Limit+1)...)
		if err != nil {
			return err
		}
		defer rows.Close()
		var last int64
		for rows.Next() {
			if len(page.Items) >= q.Limit {
				page.NextBefore = last
				break
			}
			var created float64
			var action, detail, previous, hash string
			if err := rows.Scan(&last, &created, &action, &detail, &previous, &hash); err != nil {
				return err
			}
			page.Items = append(page.Items, map[string]any{"id": last, "created": created, "action": action, "detail": detail, "previous": previous, "hash": hash})
		}
		return rows.Err()
	})
	return page, err
}

type auditSource interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}
