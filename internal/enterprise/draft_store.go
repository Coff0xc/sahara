package enterprise

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	_ "modernc.org/sqlite"
)

type DraftReview struct {
	Format    string  `json:"format"`
	Binding   Binding `json:"binding"`
	Reference string  `json:"approval_ref"`
	Reviewer  string  `json:"reviewer"`
	Action    string  `json:"action"`
	SHA       string  `json:"sha256"`
	Policy    string  `json:"policy_sha256"`
	From      int64   `json:"valid_from"`
	Until     int64   `json:"expires_at"`
}

type DraftAudit struct {
	Reserved       int    `json:"reserved_calls,omitempty"`
	ReservedMicros int64  `json:"reserved_micros,omitempty"`
	ModelRevision  string `json:"model_revision_sha256,omitempty"`
	Sequence       int    `json:"sequence"`
	Previous       string `json:"previous_sha256"`
	At             int64  `json:"at"`
	Actor          string `json:"actor"`
	Reviewer       string `json:"reviewer,omitempty"`
	Approval       string `json:"approval_ref,omitempty"`
	Decision       string `json:"decision,omitempty"`
	ReviewSHA      string `json:"review_sha256,omitempty"`
	Policy         string `json:"policy_sha256"`
	Calendar       string `json:"calendar_sha256"`
	Operation      string `json:"operation_sha256"`
	Target         string `json:"target_sha256"`
	Action         string `json:"action"`
	Result         string `json:"result"`
	Duration       int64  `json:"elapsed_us"`
}

type DraftLab struct {
	dir      string
	db       *sql.DB
	calendar CalendarPackage
	guard    DraftAuthority
	policy   string
}

const draftSchema = `
CREATE TABLE lab_home(home TEXT NOT NULL, version INTEGER NOT NULL);
CREATE TABLE draft_batch(sha TEXT PRIMARY KEY, body BLOB NOT NULL, state TEXT NOT NULL, review TEXT NOT NULL DEFAULT '');
CREATE TABLE lab_audit(seq INTEGER PRIMARY KEY, record BLOB NOT NULL, hash TEXT NOT NULL UNIQUE);
CREATE TABLE lab_preview(op TEXT PRIMARY KEY, plan BLOB NOT NULL);
CREATE TABLE lab_sync_plan(package TEXT PRIMARY KEY REFERENCES draft_batch(sha), review TEXT NOT NULL);
CREATE TABLE lab_index(package TEXT NOT NULL REFERENCES draft_batch(sha), ordinal INTEGER NOT NULL, object TEXT NOT NULL, revision TEXT NOT NULL, language TEXT NOT NULL, PRIMARY KEY(package,ordinal));
CREATE TABLE lab_copy(package TEXT PRIMARY KEY REFERENCES draft_batch(sha), body BLOB NOT NULL);
CREATE TABLE lab_active(id INTEGER PRIMARY KEY CHECK(id=1), package TEXT NOT NULL REFERENCES draft_batch(sha));
`

func trustedMaterial(dir, name string, dest any) error {
	path := filepath.Join(dir, name)
	st, err := privatefile.StatRegular(path)
	if err != nil || st.Size() > 1<<16 {
		return ErrPolicy
	}
	f, err := os.Open(path)
	if err != nil {
		return ErrPolicy
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(st, opened) {
		return ErrPolicy
	}
	raw, err := io.ReadAll(io.LimitReader(f, 1<<16+1))
	if err != nil || int64(len(raw)) != st.Size() || !strictMaterial(raw, dest) {
		return ErrPolicy
	}
	after, err := privatefile.StatRegular(path)
	if err != nil || !os.SameFile(opened, after) {
		return ErrPolicy
	}
	return nil
}

func draftAuthority(dir string, p CalendarPackage, now time.Time) (DraftAuthority, string, error) {
	var g DraftAuthority
	if trustedMaterial(dir, "sahara-ai-authority.json", &g) != nil || g.Format != "sahara-ai-lab-v1" ||
		g.Binding != p.Binding || g.Calendar != p.SHA256 || g.Template != DraftTemplate ||
		!calendarLabel(g.Publisher.ID) || !calendarLabel(g.Reviewer) || g.Publisher.ID == g.Reviewer ||
		g.TimeoutMS < 1 || g.TimeoutMS > 2000 || g.MaxCalls < 0 || g.MaxCalls > 100 || g.UnitMicros < 0 || g.UnitMicros > 1000000 ||
		g.MaxMicros < 0 || g.MaxMicros > 100000000 || g.Operations < 0 || g.Operations > 100 || g.Retries < 0 || g.Retries > 3 ||
		!g.Local.valid() || g.Cooldown < 0 || g.Cooldown > 86400 || len(g.Allowed) > 3 {
		return g, "", ErrPolicy
	}
	for i, s := range g.Allowed {
		if !slices.Contains([]string{"rebuild_index", "retry_sync", "activate_package"}, s) || slices.Contains(g.Allowed[:i], s) {
			return g, "", ErrPolicy
		}
	}
	policy, err := LoadSitePolicy(filepath.Join(dir, "sahara-ai-policy.json"))
	if err != nil {
		return g, "", ErrPolicy
	}
	auth, err := policy.Authorize(p.Binding, g.Publisher, Permission{Action: "publish", Class: "scenario"}, now)
	if err != nil {
		return g, "", ErrPolicy
	}
	stable := g
	stable.Automatic = false
	if stable.Local != nil {
		cfg := *stable.Local
		cfg.Enabled = false
		stable.Local = &cfg
	}
	return g, digest([2]string{auth, digest(stable)}), nil
}

func (l *DraftLab) recheck(now time.Time, automatic bool) error {
	p, err := LoadCalendar(l.dir, l.calendar.Binding)
	if err != nil || p.SHA256 != l.calendar.SHA256 {
		return ErrPolicy
	}
	g, sha, err := draftAuthority(l.dir, p, now)
	if err != nil || sha != l.policy || automatic && !g.Automatic {
		return ErrPolicy
	}
	return nil
}

func (l *DraftLab) review(action, sha string, now time.Time) (DraftReview, error) {
	var r DraftReview
	if trustedMaterial(l.dir, "sahara-ai-review.json", &r) != nil || r.Format != "sahara-ai-review-v1" ||
		r.Binding != l.calendar.Binding || !calendarLabel(r.Reference) || r.Reviewer != l.guard.Reviewer ||
		r.Policy != l.policy || r.Action != action || r.SHA != sha || r.From <= 0 || r.From > now.Unix() || r.Until <= now.Unix() ||
		r.Until-r.From > 86400 {
		return DraftReview{}, ErrPolicy
	}
	return r, nil
}

func OpenDraftLab(ctx context.Context, dir string, b Binding, now time.Time) (*DraftLab, error) {
	p, err := LoadCalendar(dir, b)
	if err != nil {
		return nil, err
	}
	g, sha, err := draftAuthority(dir, p, now)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "sahara-synthetic-materials.db")
	if err := privatefile.EnsureStateDatabase(path); err != nil {
		return nil, err
	}
	dsn, err := sqliteutil.DSN(path, url.Values{"mode": {"rw"}, "_pragma": {"foreign_keys(ON)", "busy_timeout(5000)", "synchronous(FULL)"}, "_txlock": {"immediate"}})
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	ready := false
	defer func() {
		if !ready {
			db.Close()
		}
	}()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var n int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&n); err != nil {
		return nil, err
	}
	if n == 0 {
		if _, err = tx.ExecContext(ctx, draftSchema); err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO lab_home VALUES (?,1)", b.Key()); err != nil {
			return nil, err
		}
	}
	var home string
	if tx.QueryRowContext(ctx, "SELECT home FROM lab_home WHERE version=1").Scan(&home) != nil || home != b.Key() {
		return nil, ErrScope
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	ready = true
	return &DraftLab{dir: dir, calendar: p, guard: g, policy: sha, db: db}, nil
}

func (l *DraftLab) Close() error { return l.db.Close() }

func draftRecords(ctx context.Context, tx *sql.Tx) ([]DraftAudit, error) {
	rows, err := tx.QueryContext(ctx, "SELECT seq,record,hash FROM lab_audit ORDER BY seq")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []DraftAudit{}
	previous := ""
	for rows.Next() {
		var index int
		var raw []byte
		var hash string
		var a DraftAudit
		if rows.Scan(&index, &raw, &hash) != nil || len(raw) > 4096 || json.Unmarshal(raw, &a) != nil || a.Previous != previous ||
			index != len(list)+1 || a.Sequence != index || hash != digest(a) || index > 4096 {
			return nil, ErrDraft
		}
		canonical, _ := json.Marshal(a)
		if !bytes.Equal(raw, canonical) {
			return nil, ErrDraft
		}
		previous = hash
		list = append(list, a)
	}
	return list, rows.Err()
}

func (l *DraftLab) audit(ctx context.Context, tx *sql.Tx, history []DraftAudit, at time.Time, elapsed time.Duration, action, result, op, target string, r DraftReview) error {
	a := DraftAudit{At: at.Unix(), Actor: l.guard.Publisher.ID, Reviewer: r.Reviewer, Approval: r.Reference,
		Policy: l.policy, Calendar: l.calendar.SHA256, Operation: op, Target: target, Action: action, Result: result, Duration: elapsed.Microseconds()}
	if r.Reference != "" {
		a.Decision, a.ReviewSHA = r.Action, digest(r)
	}
	return appendDraftAudit(ctx, tx, history, a)
}

func appendDraftAudit(ctx context.Context, tx *sql.Tx, history []DraftAudit, a DraftAudit) error {
	if len(history) >= 4096 {
		return ErrDraft
	}
	a.Sequence = len(history) + 1
	if len(history) > 0 {
		last := history[len(history)-1]
		if last.At > a.At {
			return ErrDraft
		}
		a.Previous = digest(last)
	}
	raw, err := json.Marshal(a)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO lab_audit VALUES(?,?,?)", a.Sequence, raw, digest(a))
	return err
}

func (l *DraftLab) readEntry(ctx context.Context, tx *sql.Tx, sha string) (DraftEntry, error) {
	entry := DraftEntry{SHA: sha}
	var raw []byte
	if !calendarDigest(sha) {
		return entry, ErrDraft
	}
	if err := tx.QueryRowContext(ctx, "SELECT body,state,review FROM draft_batch WHERE sha=?", sha).Scan(&raw, &entry.State, &entry.Review); err != nil {
		return entry, err
	}
	if len(raw) > 1<<20 || json.Unmarshal(raw, &entry.Batch) != nil || digest(entry.Batch) != sha ||
		!slices.Contains([]string{"pending", "approved", "rejected", "superseded"}, entry.State) ||
		validateDraft(l.calendar, entry.Batch) != nil {
		return DraftEntry{}, ErrDraft
	}
	canonical, _ := json.Marshal(entry.Batch)
	if !bytes.Equal(raw, canonical) {
		return DraftEntry{}, ErrDraft
	}
	if entry.State == "approved" || entry.State == "rejected" {
		rows, err := draftRecords(ctx, tx)
		if err != nil {
			return DraftEntry{}, err
		}
		if !slices.ContainsFunc(rows, func(r DraftAudit) bool {
			return r.Target == sha && r.Approval == entry.Review && r.Result == entry.State && r.Calendar == entry.Batch.Calendar &&
				r.Policy == entry.Batch.Policy && calendarLabel(r.Approval)
		}) {
			return DraftEntry{}, ErrDraft
		}
	}
	return entry, nil
}

func (l *DraftLab) storeDraft(ctx context.Context, tx *sql.Tx, b DraftBatch, now time.Time, started time.Time) (DraftEntry, error) {
	sha := digest(b)
	if b.Policy != l.policy || validateDraft(l.calendar, b) != nil ||
		b.Generator == modelRanker && (l.guard.Local == nil || b.ModelRevision != l.guard.Local.Revision ||
			b.Calls > l.guard.MaxCalls || b.Estimated != int64(b.Calls)*l.guard.UnitMicros || b.Estimated > l.guard.MaxMicros) {
		return DraftEntry{}, ErrDraft
	}
	prior, err := l.readEntry(ctx, tx, sha)
	if err == nil {
		return prior, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return DraftEntry{}, err
	}
	records, err := draftRecords(ctx, tx)
	if err != nil {
		return DraftEntry{}, err
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return DraftEntry{}, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO draft_batch(sha,body,state) VALUES (?,?,'pending')", sha, raw); err != nil {
		return DraftEntry{}, err
	}
	action := "propose"
	if b.Parent != "" {
		action = "revise"
		if _, err = tx.ExecContext(ctx, "UPDATE draft_batch SET state='superseded' WHERE sha=? AND state='pending'", b.Parent); err != nil {
			return DraftEntry{}, err
		}
	}
	if err = l.recheck(now.Add(time.Since(started)), false); err != nil {
		return DraftEntry{}, err
	}
	if err = l.audit(ctx, tx, records, now, time.Since(started), action, "pending", sha, sha, DraftReview{}); err != nil {
		return DraftEntry{}, err
	}
	if err = tx.Commit(); err != nil {
		return DraftEntry{}, err
	}
	return DraftEntry{SHA: sha, State: "pending", Batch: b}, nil
}

func (l *DraftLab) Propose(ctx context.Context, now time.Time, selector DraftSelector) (DraftEntry, error) {
	started := time.Now()
	if l.recheck(now, false) != nil {
		return DraftEntry{}, ErrPolicy
	}
	b, err := makeDraft(ctx, l.calendar, l.guard, l.policy, selector)
	if err != nil {
		return DraftEntry{}, err
	}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return DraftEntry{}, err
	}
	defer tx.Rollback()
	return l.storeDraft(ctx, tx, b, now, started)
}

func (l *DraftLab) ReviewDraft(ctx context.Context, now time.Time, action, sha string, edit DraftEdit) (DraftEntry, error) {
	started := time.Now()
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return DraftEntry{}, err
	}
	defer tx.Rollback()
	if err = l.recheck(now, false); err != nil {
		return DraftEntry{}, err
	}
	item, err := l.readEntry(ctx, tx, sha)
	if err != nil {
		return DraftEntry{}, err
	}
	if action == "inspect" || action == "replay" && item.State == "approved" {
		return item, nil
	}
	if item.State != "pending" || item.Batch.Policy != l.policy {
		return DraftEntry{}, ErrDraft
	}
	if action == "revise" {
		b := item.Batch
		if edit.Index < 1 || edit.Index > len(b.Documents) || b.Edits >= 25 {
			return DraftEntry{}, ErrDraft
		}
		d := &b.Documents[edit.Index-1]
		if d.Choice.Purpose == edit.Purpose {
			return DraftEntry{}, ErrDraft
		}
		d.Choice.Purpose = edit.Purpose
		if *d, err = renderDraft(*d); err != nil {
			return DraftEntry{}, err
		}
		b.Parent, b.Edits = sha, b.Edits+1
		return l.storeDraft(ctx, tx, b, now, started)
	}
	if action != "approve" && action != "reject" {
		return DraftEntry{}, ErrDraft
	}
	history, err := draftRecords(ctx, tx)
	if err != nil {
		return DraftEntry{}, err
	}
	review, err := l.review(action, sha, now.Add(time.Since(started)))
	if err != nil {
		return DraftEntry{}, err
	}
	item.State = "approved"
	if action == "reject" {
		item.State = "rejected"
	}
	item.Review = review.Reference
	if _, err = tx.ExecContext(ctx, "UPDATE draft_batch SET state=?,review=? WHERE sha=? AND state='pending'", item.State, item.Review, sha); err != nil {
		return DraftEntry{}, err
	}
	// Only a prior package decision can establish this fixed local destination.
	if item.State == "approved" && slices.Contains(l.guard.Allowed, "retry_sync") {
		if _, err = tx.ExecContext(ctx, "INSERT INTO lab_sync_plan VALUES(?,?)", sha, item.Review); err != nil {
			return DraftEntry{}, err
		}
	}
	if err = l.audit(ctx, tx, history, now, time.Since(started), action, item.State, sha, sha, review); err != nil {
		return DraftEntry{}, err
	}
	if err = l.recheck(now.Add(time.Since(started)), false); err != nil {
		return DraftEntry{}, err
	}
	if check, err := l.review(action, sha, now.Add(time.Since(started))); err != nil || check != review {
		return DraftEntry{}, ErrPolicy
	}
	if err = tx.Commit(); err != nil {
		return DraftEntry{}, err
	}
	return item, nil
}

type DraftInventory struct {
	Allowance *ModelAllowance `json:"model_allowance,omitempty"`
	Policy    string          `json:"policy_sha256"`
	Pending   []string        `json:"pending"`
	History   []DraftAudit    `json:"history"`
}

func (l *DraftLab) DraftQueue(ctx context.Context, now time.Time) (DraftInventory, error) {
	q := DraftInventory{Policy: l.policy, Pending: []string{}}
	if err := l.recheck(now, false); err != nil {
		return DraftInventory{}, err
	}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return DraftInventory{}, err
	}
	defer tx.Rollback()
	if q.History, err = draftRecords(ctx, tx); err != nil {
		return DraftInventory{}, err
	}
	if q.Allowance, err = l.allowance(q.History); err != nil {
		return DraftInventory{}, err
	}
	rows, err := tx.QueryContext(ctx, "SELECT sha FROM draft_batch WHERE state='pending' ORDER BY rowid")
	if err != nil {
		return DraftInventory{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var sha string
		if rows.Scan(&sha) != nil || !calendarDigest(sha) {
			return DraftInventory{}, ErrDraft
		}
		q.Pending = append(q.Pending, sha)
	}
	return q, rows.Err()
}
