package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
)

// Extend the existing case assignment history. A later assignment or close
// cannot inherit an obsolete deadline. No original evidence is copied.
const dutySchema = `CREATE TABLE IF NOT EXISTS enterprise_case_duties (
 case_id TEXT NOT NULL,version INTEGER NOT NULL,task TEXT NOT NULL,due_at INTEGER NOT NULL,
 PRIMARY KEY(case_id,version), FOREIGN KEY(case_id,version)
 REFERENCES investigation_case_assignment_history(case_id,version));`

type Duty struct {
	Case string `json:"case_id"`
	Task string `json:"task"`
	Due  int64  `json:"due_at"`
}
type DutyChange struct {
	Duty
	Operation string `json:"operation_id"`
	Version   *int   `json:"expected_version"`
	Assignee  string `json:"assignee"`
}
type DutyItem struct {
	Duty
	Owner   string `json:"owner"`
	Status  string `json:"status"`
	Version int    `json:"version"`
}

func (s *Store) OpenDuties(ctx context.Context, b enterprise.Binding, offset int) ([]DutyItem, int, error) {
	rows := []DutyItem{}
	var total int
	if offset < 0 || offset > maxSiteCases {
		return nil, 0, ErrAssignmentInput
	}
	err := s.Read(ctx, func(tx *sql.Tx) error {
		if err := requireEnterpriseHome(ctx, tx, b, false); err != nil {
			return err
		}
		var exists bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='enterprise_case_duties')").Scan(&exists); err != nil {
			return err
		}
		const open = " FROM investigation_cases c LEFT JOIN investigation_case_assignments a ON a.case_id=c.id"
		const where = " WHERE coalesce(a.status,'open')='open'"
		if err := tx.QueryRowContext(ctx, "SELECT count(*)"+open+where).Scan(&total); err != nil {
			return err
		}
		fields, join := "'',0", ""
		if exists {
			fields = "coalesce(d.task,''),coalesce(d.due_at,0)"
			join = " LEFT JOIN enterprise_case_duties d ON d.case_id=c.id AND d.version=a.version"
		}
		r, err := tx.QueryContext(ctx, "SELECT c.id,coalesce(a.owner,''),coalesce(a.version,0),"+fields+open+join+where+" ORDER BY c.created_ms DESC,c.id LIMIT 20 OFFSET ?", offset)
		if err != nil {
			return err
		}
		defer r.Close()
		for r.Next() {
			item := DutyItem{Status: "open"}
			if err = r.Scan(&item.Case, &item.Owner, &item.Version, &item.Task, &item.Due); err != nil {
				return err
			}
			rows = append(rows, item)
		}
		return r.Err()
	})
	if err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

type scopedDuty struct {
	Duty
	home enterprise.Binding
}

func (s *Store) AssignDuty(ctx context.Context, b enterprise.Binding, d DutyChange, check func(context.Context, string) error) (AssignmentChange, error) {
	actor, _ := ctx.Value(actorKey{}).(auditActor)
	if actor.Role != "administrator" || actor.Reference == "" {
		return AssignmentChange{}, ErrAssignmentActor
	}
	if !slices.Contains([]string{"triage", "verify", "handoff"}, d.Task) {
		return AssignmentChange{}, ErrAssignmentInput
	}
	return s.changeAssignment(ctx, d.Case, AssignmentInput{Operation: d.Operation, Action: "assign", Expected: d.Version, Assignee: d.Assignee}, check, &scopedDuty{d.Duty, b})
}

func checkDutyReplay(ctx context.Context, tx *sql.Tx, d *scopedDuty, old AssignmentChange) error {
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='enterprise_case_duties')").Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return ErrStateConflict
	}
	var task string
	var due int64
	err := tx.QueryRowContext(ctx, "SELECT task,due_at FROM enterprise_case_duties WHERE case_id=? AND version=?", old.CaseID, old.Version).Scan(&task, &due)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err != nil || task != d.Task || due != d.Due {
		return ErrStateConflict
	}
	return nil
}

func (s *Store) writeDuty(ctx context.Context, tx *sql.Tx, d *scopedDuty, state Assignment) error {
	now := time.Now().Unix()
	if d.Due <= now || d.Due > now+365*86400 {
		return ErrAssignmentInput
	}
	if err := s.managementSchema(ctx, tx, dutySchema, "enterprise_case_duties"); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO enterprise_case_duties VALUES(?,?,?,?)", d.Case, state.Version, d.Task, d.Due); err != nil {
		return err
	}
	return s.Audit(ctx, tx, "enterprise_duty_assigned", map[string]any{"case_id": d.Case, "revision": state.Version, "task": d.Task, "due_at": d.Due, "site": d.home.Site})
}
