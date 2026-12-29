package enterprise

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"
)

// No destination, caller-supplied script, identifiers or arbitrary payload
// crosses the selector boundary. The input is a closed, ordered action list.
type RemediationSelector func(context.Context, []string) ([]byte, error)

type RemediationHealth struct {
	SyncPlanned bool   `json:"local_sync_planned"`
	Indexed     bool   `json:"index_complete"`
	Copied      bool   `json:"local_copy_verified"`
	Active      string `json:"active_package_sha256"`
}

type RemediationPlan struct {
	ModelRevision string            `json:"model_revision_sha256,omitempty"`
	Format        string            `json:"format"`
	Binding       Binding           `json:"binding"`
	Calendar      string            `json:"calendar_sha256"`
	Policy        string            `json:"policy_sha256"`
	Package       string            `json:"package_sha256"`
	Health        RemediationHealth `json:"health"`
	Options       []string          `json:"options"`
	Action        string            `json:"action"`
	Source        string            `json:"source"`
	ManualOnly    bool              `json:"manual_only"`
	Generation    int               `json:"generation"`
}

type RemediationPreview struct {
	Operation string          `json:"operation_sha256,omitempty"`
	Plan      RemediationPlan `json:"plan"`
}

type RemediationReceipt struct {
	Operation string             `json:"operation_sha256"`
	Action    string             `json:"action"`
	Package   string             `json:"package_sha256"`
	Result    string             `json:"result"`
	Reference string             `json:"approval_ref,omitempty"`
	Observed  *RemediationHealth `json:"observed,omitempty"`
}

func healthOf(ctx context.Context, tx *sql.Tx, item DraftEntry) (RemediationHealth, error) {
	var h RemediationHealth
	if item.State != "approved" {
		return h, ErrDraft
	}
	rows, err := tx.QueryContext(ctx, "SELECT ordinal,object,revision,language FROM lab_index WHERE package=? ORDER BY ordinal", item.SHA)
	if err != nil {
		return h, err
	}
	defer rows.Close()
	n, valid := 0, true
	for rows.Next() {
		var seq int
		var obj, ref, lang string
		if err = rows.Scan(&seq, &obj, &ref, &lang); err != nil {
			return h, err
		}
		if n >= len(item.Batch.Documents) {
			valid = false
			continue
		}
		d := item.Batch.Documents[n]
		n++
		if seq != n || obj != d.Object || ref != d.Revision || lang != d.Choice.Language {
			valid = false
		}
	}
	if err = rows.Err(); err != nil {
		return h, err
	}
	h.Indexed = valid && n == len(item.Batch.Documents)
	var copyBytes []byte
	if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM lab_sync_plan WHERE package=? AND review=?)", item.SHA, item.Review).Scan(&h.SyncPlanned); err != nil {
		return h, err
	}
	err = tx.QueryRowContext(ctx, "SELECT body FROM lab_copy WHERE package=?", item.SHA).Scan(&copyBytes)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return h, err
	}
	raw, _ := json.Marshal(item.Batch)
	h.Copied = bytes.Equal(raw, copyBytes)
	err = tx.QueryRowContext(ctx, "SELECT package FROM lab_active WHERE id=1").Scan(&h.Active)
	if errors.Is(err, sql.ErrNoRows) {
		return h, nil
	}
	if err != nil || !calendarDigest(h.Active) {
		return h, ErrDraft
	}
	return h, nil
}

func (l *DraftLab) options(h RemediationHealth, sha string) []string {
	out := []string{}
	for _, s := range l.guard.Allowed {
		if s == "retry_sync" && h.SyncPlanned && !h.Copied || s == "rebuild_index" && !h.Indexed || s == "activate_package" && h.Active != sha && h.Copied && h.Indexed {
			out = append(out, s)
		}
	}
	return out
}

func remediationGeneration(history []DraftAudit) int {
	n := 0
	for _, a := range history {
		if a.Result == "applied" {
			n++
		}
	}
	return n
}

func (l *DraftLab) PreviewRemediation(ctx context.Context, now time.Time, sha string, selector RemediationSelector) (RemediationPreview, error) {
	return l.previewRemediation(ctx, now, sha, selector, nil)
}

func (l *DraftLab) previewRemediation(ctx context.Context, now time.Time, sha string, selector RemediationSelector, expected *RemediationPlan) (RemediationPreview, error) {
	var empty RemediationPreview
	started := time.Now()
	if l.recheck(now, false) != nil {
		return empty, ErrPolicy
	}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return empty, err
	}
	defer tx.Rollback()
	history, err := draftRecords(ctx, tx)
	if err != nil {
		return empty, err
	}
	item, err := l.readEntry(ctx, tx, sha)
	if err != nil || item.State != "approved" {
		return empty, ErrDraft
	}
	h, err := healthOf(ctx, tx, item)
	if err != nil {
		return empty, err
	}
	plan := RemediationPlan{Format: "sahara-remediation-v1", Binding: l.calendar.Binding, Policy: l.policy, Calendar: l.calendar.SHA256,
		Package: sha, Health: h, Options: l.options(h, sha), Source: "disabled", ManualOnly: true, Generation: remediationGeneration(history)}
	if expected != nil && (plan.Health != expected.Health || plan.Generation != expected.Generation || !slices.Equal(plan.Options, expected.Options)) {
		return empty, ErrDraft
	}
	if len(plan.Options) == 0 {
		plan.Source = "no_allowed_action"
		return RemediationPreview{Plan: plan}, nil
	}
	plan.Action = plan.Options[0]
	if selector != nil && l.recheck(now.Add(time.Since(started)), true) == nil {
		choices := slices.Clone(plan.Options)
		raw, source := callLocal(ctx, l.guard.TimeoutMS, func(ctx context.Context) ([]byte, error) { return selector(ctx, choices) })
		plan.Source = source
		if source == "selector" {
			var choice struct {
				Action string `json:"action"`
			}
			if strictMaterial(raw, &choice) && slices.Contains(plan.Options, choice.Action) {
				plan.Source, plan.Action, plan.ManualOnly = "synthetic-selector-v1", choice.Action, false
				if expected != nil {
					if !l.modelEnabled(now.Add(time.Since(started)), true) {
						return empty, ErrPolicy
					}
					plan.Source, plan.ModelRevision = modelRanker, l.guard.Local.Revision
				}
			} else {
				plan.Source = "invalid"
			}
		}
	}
	op := digest(plan)
	raw, _ := json.Marshal(plan)
	if l.recheck(now.Add(time.Since(started)), false) != nil {
		return empty, ErrPolicy
	}
	write, err := tx.ExecContext(ctx, "INSERT INTO lab_preview VALUES(?,?) ON CONFLICT(op) DO NOTHING", op, raw)
	if err != nil {
		return empty, err
	}
	if n, err := write.RowsAffected(); err != nil {
		return empty, err
	} else if n > 0 {
		if err = l.audit(ctx, tx, history, now, time.Since(started), plan.Action, "preview", op, sha, DraftReview{}); err != nil {
			return empty, err
		}
	}
	if err = tx.Commit(); err != nil {
		return empty, err
	}
	return RemediationPreview{Operation: op, Plan: plan}, nil
}

// All effects are local derived data and share a transaction with their
// verified receipt. There is no dispatch to a real service or network.
func materialize(ctx context.Context, tx *sql.Tx, p RemediationPlan, item DraftEntry) (RemediationHealth, error) {
	var err error
	switch p.Action {
	case "retry_sync":
		raw, _ := json.Marshal(item.Batch)
		_, err = tx.ExecContext(ctx, "INSERT INTO lab_copy VALUES(?,?) ON CONFLICT(package) DO UPDATE SET body=excluded.body", p.Package, raw)
	case "rebuild_index":
		if _, err = tx.ExecContext(ctx, "DELETE FROM lab_index WHERE package=?", p.Package); err != nil {
			return p.Health, err
		}
		stmt, e := tx.PrepareContext(ctx, "INSERT INTO lab_index VALUES(?,?,?,?,?)")
		if e != nil {
			return p.Health, e
		}
		defer stmt.Close()
		for i, d := range item.Batch.Documents {
			if _, err = stmt.ExecContext(ctx, p.Package, i+1, d.Object, d.Revision, d.Choice.Language); err != nil {
				return p.Health, err
			}
		}
	case "activate_package":
		if !p.Health.Copied || !p.Health.Indexed {
			return p.Health, ErrDraft
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO lab_active VALUES(1,?) ON CONFLICT(id) DO UPDATE SET package=excluded.package", p.Package)
	default:
		return p.Health, ErrDraft
	}
	if err != nil {
		return p.Health, err
	}
	observed, err := healthOf(ctx, tx, item)
	expected := p.Health
	switch p.Action {
	case "retry_sync":
		expected.Copied = true
	case "rebuild_index":
		expected.Indexed = true
	case "activate_package":
		expected.Active = p.Package
	}
	if err != nil || observed != expected {
		return p.Health, ErrDraft
	}
	return observed, nil
}

func (l *DraftLab) ApplyRemediation(ctx context.Context, now time.Time, op string, manual bool) (RemediationReceipt, error) {
	var out RemediationReceipt
	if !calendarDigest(op) {
		return out, ErrDraft
	}
	started := time.Now()
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	history, err := draftRecords(ctx, tx)
	if err != nil {
		return out, err
	}
	var plan RemediationPlan
	var raw []byte
	if err = tx.QueryRowContext(ctx, "SELECT plan FROM lab_preview WHERE op=?", op).Scan(&raw); err != nil {
		return out, err
	}
	if !strictMaterial(raw, &plan) || digest(plan) != op || plan.Format != "sahara-remediation-v1" || plan.Binding != l.calendar.Binding ||
		plan.Calendar != l.calendar.SHA256 || !calendarDigest(plan.Package) || !slices.Contains([]string{"rebuild_index", "retry_sync", "activate_package"}, plan.Action) {
		return out, ErrDraft
	}
	out = RemediationReceipt{Operation: op, Action: plan.Action, Package: plan.Package}
	var approval DraftReview
	record := func(result string) (RemediationReceipt, error) {
		out.Result, out.Reference = result, approval.Reference
		if err := l.audit(ctx, tx, history, now, time.Since(started), plan.Action, result, op, plan.Package, approval); err != nil {
			return RemediationReceipt{}, err
		}
		if err := tx.Commit(); err != nil {
			return RemediationReceipt{}, err
		}
		return out, nil
	}
	at := func() time.Time { return now.Add(time.Since(started)) }
	if plan.Policy != l.policy || l.recheck(at(), false) != nil {
		return record("authorization_changed")
	}
	canDispatch := plan.Source == "synthetic-selector-v1" && l.guard.Local == nil
	if plan.Source == modelRanker && l.guard.Local != nil && plan.ModelRevision == l.guard.Local.Revision {
		canDispatch = l.modelEnabled(at(), true)
	}
	if !manual && (plan.ManualOnly || !canDispatch || l.recheck(at(), true) != nil) {
		return record("automatic_stopped")
	}
	mode := "apply"
	if manual {
		mode = "manual"
	}
	if approval, err = l.review(mode, op, at()); err != nil {
		return record("approval_required")
	}
	count, failed := 0, 0
	var last int64
	for _, a := range history {
		if a.Operation == op && a.Result == "applied" {
			return record("duplicate")
		}
		if a.Calendar == plan.Calendar && (a.Result == "applied" || a.Result == "failed") {
			count++
			last = a.At
			// Switching between fallback and selector must not reset retries.
			if a.Target == plan.Package && a.Action == plan.Action {
				if a.Result == "applied" {
					failed = 0
				} else {
					failed++
				}
			}
		}
	}
	if failed > l.guard.Retries {
		return record("retry_exhausted")
	}
	if count >= l.guard.Operations {
		return record("budget_exhausted")
	}
	if count != 0 && now.Unix()-last < int64(l.guard.Cooldown) {
		return record("cooldown")
	}
	if remediationGeneration(history) != plan.Generation {
		return record("stale")
	}
	item, err := l.readEntry(ctx, tx, plan.Package)
	if err != nil || item.State != "approved" {
		return record("unverified_package")
	}
	h, err := healthOf(ctx, tx, item)
	if err != nil {
		return record("health_unavailable")
	}
	out.Observed = &h
	if h != plan.Health || !slices.Equal(l.options(h, item.SHA), plan.Options) || !slices.Contains(plan.Options, plan.Action) {
		return record("stale")
	}
	if _, err = tx.ExecContext(ctx, "SAVEPOINT apply_material"); err != nil {
		return RemediationReceipt{}, err
	}
	observed, err := materialize(ctx, tx, plan, item)
	decision, e := l.review(mode, op, at())
	if err != nil || e != nil || decision != approval || l.recheck(at(), !manual) != nil ||
		(!manual && plan.Source == modelRanker && !l.modelEnabled(at(), true)) {
		if _, rollbackErr := tx.ExecContext(ctx, "ROLLBACK TO apply_material"); rollbackErr != nil {
			return RemediationReceipt{}, rollbackErr
		}
		if err != nil {
			return record("failed")
		}
		return record("authorization_changed")
	}
	out.Observed = &observed
	return record("applied")
}
