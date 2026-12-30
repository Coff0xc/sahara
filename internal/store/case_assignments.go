package store

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
)

// Queue changes never mutate investigation_cases or any evidence table. An
// existing case has an implicit open, unassigned revision zero until edited.
const caseAssignmentSchema = `
CREATE TABLE IF NOT EXISTS investigation_case_assignments (
 case_id TEXT PRIMARY KEY REFERENCES investigation_cases(id),
 version INTEGER NOT NULL CHECK(version>=1),
 owner TEXT NOT NULL CHECK(length(owner)<=32),
 status TEXT NOT NULL CHECK(status IN ('open','closed')),
 updated_ms INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS case_assignments_owner ON investigation_case_assignments(owner,status);
CREATE TABLE IF NOT EXISTS investigation_case_assignment_history (
 case_id TEXT NOT NULL REFERENCES investigation_case_assignments(case_id),
 version INTEGER NOT NULL CHECK(version>=1),
 operation_id TEXT NOT NULL,
 actor TEXT NOT NULL,
 action TEXT NOT NULL CHECK(action IN ('claim','assign','release','close','reopen')),
 owner TEXT NOT NULL,
 status TEXT NOT NULL CHECK(status IN ('open','closed')),
 changed_ms INTEGER NOT NULL,
 PRIMARY KEY(case_id,version),
 UNIQUE(case_id,operation_id)
);`

const MaxCaseAssignments = 512
const LegacyCaseOwner = "legacy:admin"

var (
	ErrAssignmentInput = errors.New("invalid case queue request")
	ErrAssignmentActor = errors.New("case queue role required")
	caseOperatorID     = regexp.MustCompile("^[a-z][a-z0-9-]{0,31}$")
)

type AssignmentInput struct {
	Operation string `json:"operation_id"`
	Expected  *int   `json:"expected_version"`
	Action    string `json:"action"`
	Assignee  string `json:"assignee,omitempty"`
}

func (in AssignmentInput) Valid() bool {
	if !casework.ValidID(in.Operation) || in.Expected == nil || *in.Expected < 0 || *in.Expected > MaxCaseAssignments {
		return false
	}
	switch in.Action {
	case "claim", "release", "close", "reopen":
		return in.Assignee == ""
	case "assign":
		return caseOperatorID.MatchString(in.Assignee)
	}
	return false
}

type Assignment struct {
	CaseID  string `json:"case_id"`
	Version int    `json:"version"`
	Owner   string `json:"owner"`
	Status  string `json:"status"`
	Updated int64  `json:"updated_ms"`
}

type AssignmentChange struct {
	Assignment
	Operation string `json:"operation_id"`
	Actor     string `json:"actor"`
	Action    string `json:"action"`
}

type CaseQueueItem struct {
	Assignment
	Event        string `json:"anchor_event"`
	Session      string `json:"anchor_session"`
	Retained     bool   `json:"anchor_retained"`
	CaseRevision int    `json:"case_revision"`
}

type CaseQueuePage struct {
	Items  []CaseQueueItem `json:"items"`
	Owners []string        `json:"owners"`
	Total  int             `json:"total"`
	Offset int             `json:"offset"`
	Limit  int             `json:"limit"`
}

type QueueFilter struct {
	Status, Owner     string
	Reference, Anchor string
	Unassigned        bool
	Offset, Limit     int
}

func (f QueueFilter) valid() bool {
	return (f.Status == "" || f.Status == "open" || f.Status == "closed") &&
		(f.Anchor == "" || f.Anchor == "retained" || f.Anchor == "missing") &&
		(f.Reference == "" || queueReference.MatchString(f.Reference)) &&
		(f.Owner == "" || !f.Unassigned && (f.Owner == LegacyCaseOwner || caseOperatorID.MatchString(f.Owner))) &&
		f.Offset >= 0 && f.Offset <= maxSiteCases && f.Limit > 0 && f.Limit <= 100
}

var queueReference = regexp.MustCompile(`^[0-9a-f-]{1,36}$`)

func (s *Store) CaseQueue(ctx context.Context, f QueueFilter) (CaseQueuePage, error) {
	page := CaseQueuePage{Items: []CaseQueueItem{}, Owners: []string{}, Offset: f.Offset, Limit: f.Limit}
	if !f.valid() {
		return page, ErrAssignmentInput
	}
	err := s.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT DISTINCT owner FROM investigation_case_assignments WHERE owner<>'' ORDER BY owner LIMIT 513`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var owner string
			if err := rows.Scan(&owner); err != nil {
				rows.Close()
				return err
			}
			page.Owners = append(page.Owners, owner)
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}

		query := ` FROM investigation_cases c LEFT JOIN investigation_case_assignments a ON a.case_id=c.id WHERE 1=1`
		var args []any
		if f.Reference != "" {
			query += " AND (instr(c.id,?)>0 OR instr(c.anchor_event,?)>0 OR instr(c.anchor_session,?)>0)"
			args = append(args, f.Reference, f.Reference, f.Reference)
		}
		if f.Anchor != "" {
			query += " AND EXISTS(SELECT 1 FROM events WHERE id=c.anchor_event)=?"
			args = append(args, f.Anchor == "retained")
		}
		if f.Status != "" {
			query += " AND COALESCE(a.status,'open')=?"
			args = append(args, f.Status)
		}
		if f.Unassigned || f.Owner != "" {
			query += " AND COALESCE(a.owner,'')=?"
			args = append(args, f.Owner)
		}
		if err := tx.QueryRowContext(ctx, "SELECT count(*)"+query, args...).Scan(&page.Total); err != nil {
			return err
		}
		const columns = `SELECT c.id,c.anchor_event,c.anchor_session,c.revision,
            EXISTS(SELECT 1 FROM events WHERE id=c.anchor_event),
            COALESCE(a.owner,''),COALESCE(a.status,'open'),COALESCE(a.version,0),COALESCE(a.updated_ms,c.created_ms) AS modified`
		rows, err = tx.QueryContext(ctx, columns+query+" ORDER BY modified DESC,c.id LIMIT ? OFFSET ?", append(args, f.Limit, f.Offset)...)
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
			page.Items = append(page.Items, item)
		}
		return rows.Err()
	})
	return page, err
}

func assignmentState(ctx context.Context, tx *sql.Tx, id string) (Assignment, error) {
	a := Assignment{CaseID: id}
	err := tx.QueryRowContext(ctx, `SELECT COALESCE(a.owner,''),COALESCE(a.status,'open'),
        COALESCE(a.version,0),COALESCE(a.updated_ms,c.created_ms) FROM investigation_cases c
        LEFT JOIN investigation_case_assignments a ON c.id=a.case_id WHERE c.id=?`, id).
		Scan(&a.Owner, &a.Status, &a.Version, &a.Updated)
	return a, caseMissing(err)
}

type AssignmentHistory struct {
	Current Assignment         `json:"current"`
	Items   []AssignmentChange `json:"items"`
	Offset  int                `json:"offset"`
	Limit   int                `json:"limit"`
}

const assignmentColumns = `SELECT case_id,version,operation_id,actor,action,owner,status,changed_ms
    FROM investigation_case_assignment_history WHERE case_id=?`

func (change *AssignmentChange) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&change.CaseID, &change.Version, &change.Operation, &change.Actor, &change.Action,
		&change.Owner, &change.Status, &change.Updated)
}

func (s *Store) AssignmentHistory(ctx context.Context, id string, offset, limit int) (AssignmentHistory, error) {
	page := AssignmentHistory{Items: []AssignmentChange{}, Offset: offset, Limit: limit}
	if !casework.ValidID(id) || offset < 0 || offset > MaxCaseAssignments || limit < 1 || limit > 100 {
		return page, ErrAssignmentInput
	}
	err := s.Read(ctx, func(tx *sql.Tx) error {
		var err error
		page.Current, err = assignmentState(ctx, tx, id)
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, assignmentColumns+" ORDER BY version DESC LIMIT ? OFFSET ?", id, limit, offset)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var change AssignmentChange
			if err = change.scan(rows); err != nil {
				return err
			}
			page.Items = append(page.Items, change)
		}
		return rows.Err()
	})
	return page, err
}

// The role and actor come only from the trusted authentication middleware.
// Check is called inside the serialized write to revalidate the requesting
// account and (for assign) the new target against the external registry.
func (s *Store) ChangeAssignment(ctx context.Context, id string, in AssignmentInput, check func(context.Context, string) error) (AssignmentChange, error) {
	return s.changeAssignment(ctx, id, in, check, nil)
}

func (s *Store) changeAssignment(ctx context.Context, id string, in AssignmentInput, check func(context.Context, string) error, duty *scopedDuty) (AssignmentChange, error) {
	var change AssignmentChange
	if !casework.ValidID(id) || !in.Valid() {
		return change, ErrAssignmentInput
	}
	actor, _ := ctx.Value(actorKey{}).(auditActor)
	self, named := strings.CutPrefix(actor.ID, "operator:")
	if !((actor.ID == LegacyCaseOwner && actor.Role == "admin") ||
		(named && (actor.Role == "analyst" || actor.Role == "administrator") && caseOperatorID.MatchString(self))) || check == nil {
		return change, ErrAssignmentActor
	}

	err := s.Write(ctx, func(tx *sql.Tx) error {
		if duty != nil {
			if err := requireEnterpriseHome(ctx, tx, duty.home, false); err != nil {
				return err
			}
		}
		var old AssignmentChange
		err := old.scan(tx.QueryRowContext(ctx, assignmentColumns+" AND operation_id=?", id, in.Operation))
		if err == nil {
			if old.Actor != actor.ID || old.Action != in.Action || old.Version != *in.Expected+1 ||
				(in.Action == "assign" && old.Owner != in.Assignee) {
				return ErrStateConflict
			}
			if err := check(ctx, ""); err != nil {
				return err
			}
			if duty != nil {
				if err := checkDutyReplay(ctx, tx, duty, old); err != nil {
					return err
				}
			}
			change = old
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		state, err := assignmentState(ctx, tx, id)
		if err != nil {
			return err
		}
		if state.Version != *in.Expected || (state.Status == "closed") != (in.Action == "reopen") {
			return ErrStateConflict
		}
		if state.Version >= MaxCaseAssignments {
			return ErrOperationCapacity
		}
		switch in.Action {
		case "claim":
			if state.Owner != "" {
				return ErrStateConflict
			}
			state.Owner = self
		case "assign":
			if state.Owner == in.Assignee && duty == nil {
				return ErrStateConflict
			}
			state.Owner = in.Assignee
		case "release":
			if state.Owner == "" {
				return ErrStateConflict
			}
			state.Owner = ""
		case "close":
			state.Status = "closed"
		case "reopen":
			state.Status, state.Owner = "open", ""
		}
		if err = check(ctx, in.Assignee); err != nil {
			return err
		}
		state.Version++
		state.Updated = time.Now().UnixMilli()
		change = AssignmentChange{Assignment: state, Actor: actor.ID, Action: in.Action, Operation: in.Operation}
		if _, err = tx.ExecContext(ctx, `INSERT INTO investigation_case_assignments(case_id,version,owner,status,updated_ms)
            VALUES(?,?,?,?,?) ON CONFLICT(case_id) DO UPDATE SET version=excluded.version,owner=excluded.owner,
            status=excluded.status,updated_ms=excluded.updated_ms`, id, state.Version, state.Owner, state.Status, state.Updated); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO investigation_case_assignment_history
            (case_id,version,operation_id,actor,action,owner,status,changed_ms) VALUES(?,?,?,?,?,?,?,?)`,
			id, state.Version, in.Operation, actor.ID, in.Action, state.Owner, state.Status, state.Updated); err != nil {
			return err
		}
		if duty != nil {
			if err := s.writeDuty(ctx, tx, duty, state); err != nil {
				return err
			}
		}
		return s.Audit(ctx, tx, "case_assignment_"+in.Action, map[string]any{"case_id": id, "operation_id": in.Operation,
			"version": state.Version, "owner": state.Owner, "status": state.Status})
	})
	return change, err
}
