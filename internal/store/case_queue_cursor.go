package store

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

var ErrQueueChanged = errors.New("case queue changed")

func validQueueMark(mark string) bool {
	if mark == "" {
		return true
	}
	if len(mark) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(mark)
	return err == nil
}

func (s *Store) queueMAC(ctx context.Context, purpose string, fields ...any) []byte {
	actor, _ := ctx.Value(actorKey{}).(auditActor)
	mac := hmac.New(sha256.New, s.AuditKey)
	mac.Write([]byte("sahara/case-queue/v1\x00"))
	// Only fixed structs and primitive values enter the signing payload.
	_ = json.NewEncoder(mac).Encode([]any{purpose, actor, fields})
	return mac.Sum(nil)
}

// Cases are never removed and revisions and assignment versions only increase,
// including releases and reopens. Their sums detect same-ms writes and ABA.
// A retained anchor can disappear independently of either version. Every event
// insertion gets a fresh, increasing SIEM sequence, so a loss changes count and
// a replacement (even with the same total) advances the maximum. These scalar
// aggregates need no row list, new replica tables or retention triggers.
func (s *Store) queueWatermark(ctx context.Context, tx *sql.Tx) (string, error) {
	var stream string
	var revisions, versions, retained, last int64
	err := tx.QueryRowContext(ctx, `SELECT
        (SELECT uuid FROM siem_stream WHERE id=1),
        (SELECT coalesce(sum(revision),0) FROM investigation_cases),
        (SELECT coalesce(sum(version),0) FROM investigation_case_assignments),
        count(*),coalesce(max(o.sequence),0)
        FROM investigation_cases c CROSS JOIN siem_offsets o
        WHERE o.kind='interaction' AND o.source_id=c.anchor_event`).
		Scan(&stream, &revisions, &versions, &retained, &last)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(s.queueMAC(ctx, "watermark", stream, revisions, versions, retained, last)), nil
}

type queueCursor struct {
	Updated int64  `json:"t"`
	ID      string `json:"i"`
	Offset  int    `json:"o"`
	Total   int    `json:"n"`
	Back    bool   `json:"b,omitempty"`
	Mark    string `json:"w"`
}

func (s *Store) cursorMAC(ctx context.Context, f QueueFilter, payload string) string {
	return base64.RawURLEncoding.EncodeToString(s.queueMAC(ctx, "cursor", f.Site, f.Scope,
		f.Status, f.Owner, f.Unassigned, f.Reference, f.Anchor, f.Limit, payload))
}

func (s *Store) queueItems(ctx context.Context, tx *sql.Tx, f QueueFilter, page *CaseQueuePage) error {
	var boundary queueCursor
	if f.Cursor != "" {
		payload, tag, ok := strings.Cut(f.Cursor, ".")
		if !ok || !hmac.Equal([]byte(tag), []byte(s.cursorMAC(ctx, f, payload))) {
			return ErrAssignmentInput
		}
		raw, err := base64.RawURLEncoding.DecodeString(payload)
		if err != nil || json.Unmarshal(raw, &boundary) != nil {
			return ErrAssignmentInput
		}
		page.Offset, page.Total = boundary.Offset, boundary.Total
	}
	mark, err := s.queueWatermark(ctx, tx)
	if err != nil {
		return err
	}
	if f.Watermark != "" && f.Watermark != mark || f.Cursor != "" && boundary.Mark != mark {
		return ErrQueueChanged
	}
	page.Watermark = mark
	where, args := f.conditions()
	if f.Cursor == "" {
		const count = `SELECT count(*) FROM investigation_cases c LEFT JOIN investigation_case_assignments a ON a.case_id=c.id WHERE 1=1`
		if err := tx.QueryRowContext(ctx, count+where, args...).Scan(&page.Total); err != nil {
			return err
		}
	}
	if page.Offset >= page.Total {
		return nil
	}
	size := min(f.Limit, page.Total-page.Offset)
	// Finish a possible timestamp tie using the second column of each
	// index, then seek strictly beyond the timestamp. A single OR predicate
	// would re-scan the prefix for large runs with identical timestamps.
	if f.Cursor != "" {
		if err := page.readRange(ctx, tx, where, args, boundary, true, size, 0); err != nil {
			return err
		}
	}
	if len(page.Items) < size {
		if err := page.readRange(ctx, tx, where, args, boundary, false, size-len(page.Items), f.Offset); err != nil {
			return err
		}
	}
	if len(page.Items) != size {
		return ErrQueueChanged
	}
	if boundary.Back {
		slices.Reverse(page.Items)
	}
	encode := func(item CaseQueueItem, offset int, back bool) string {
		raw, _ := json.Marshal(queueCursor{item.Updated, item.CaseID, offset, page.Total, back, mark})
		payload := base64.RawURLEncoding.EncodeToString(raw)
		return payload + "." + s.cursorMAC(ctx, f, payload)
	}
	if page.Offset+size < page.Total {
		page.NextCursor = encode(page.Items[size-1], page.Offset+size, false)
	}
	if page.Offset >= f.Limit {
		page.PrevCursor = encode(page.Items[0], page.Offset-f.Limit, true)
	}
	return nil
}

func (f QueueFilter) conditions() (string, []any) {
	var where string
	var args []any
	if f.Reference != "" {
		where += " AND (instr(c.id,?)>0 OR instr(c.anchor_event,?)>0 OR instr(c.anchor_session,?)>0)"
		args = append(args, f.Reference, f.Reference, f.Reference)
	}
	if f.Anchor != "" {
		where += " AND EXISTS(SELECT 1 FROM events WHERE id=c.anchor_event)=?"
		args = append(args, f.Anchor == "retained")
	}
	if f.Status != "" {
		where += " AND COALESCE(a.status,'open')=?"
		args = append(args, f.Status)
	}
	if f.Unassigned || f.Owner != "" {
		where += " AND COALESCE(a.owner,'')=?"
		args = append(args, f.Owner)
	}
	return where, args
}

// Merge two disjoint ordered indexes. Cases without an assignment sort by
// creation, all other cases (including released cases) by assignment time.
// CROSS JOIN keeps the modified index on the outside of the ID lookup.
func queueRangeSQL(where string, args []any, b queueCursor, tie bool, limit, offset int) (string, []any) {
	const columns = `,c.anchor_event,c.anchor_session,c.revision,
        EXISTS(SELECT 1 FROM events WHERE id=c.anchor_event),
        COALESCE(a.owner,''),COALESCE(a.status,'open'),COALESCE(a.version,0),`
	const created = `SELECT c.id AS case_key` + columns + `c.created_ms AS modified
        FROM investigation_cases c LEFT JOIN investigation_case_assignments a ON a.case_id=c.id WHERE a.case_id IS NULL`
	const modified = `SELECT a.case_id AS case_key` + columns + `a.updated_ms AS modified
        FROM investigation_case_assignments a CROSS JOIN investigation_cases c WHERE c.id=a.case_id`
	timeOp, idOp, order := "<", ">", " ORDER BY modified DESC,case_key ASC"
	if b.Back {
		timeOp, idOp, order = ">", "<", " ORDER BY modified ASC,case_key DESC"
	}
	var params []any
	bound := func(stamp, id string) string {
		params = append(params, args...)
		if b.ID == "" {
			return where
		}
		params = append(params, b.Updated)
		if tie {
			params = append(params, b.ID)
			return where + " AND " + stamp + "=? AND " + id + idOp + "?"
		}
		return where + " AND " + stamp + timeOp + "?"
	}
	query := created + bound("c.created_ms", "c.id") + " UNION ALL " + modified + bound("a.updated_ms", "a.case_id") + order + " LIMIT ?"
	params = append(params, limit)
	if offset != 0 {
		query += " OFFSET ?"
		params = append(params, offset)
	}
	return query, params
}

func (p *CaseQueuePage) readRange(ctx context.Context, tx *sql.Tx, where string, args []any, b queueCursor, tie bool, limit, offset int) error {
	query, params := queueRangeSQL(where, args, b, tie, limit, offset)
	rows, err := tx.QueryContext(ctx, query, params...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var item CaseQueueItem
		if err := rows.Scan(&item.CaseID, &item.Event, &item.Session, &item.CaseRevision, &item.Retained,
			&item.Owner, &item.Status, &item.Version, &item.Updated); err != nil {
			return err
		}
		p.Items = append(p.Items, item)
	}
	return rows.Err()
}
