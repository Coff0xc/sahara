package regional

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"strings"

	"github.com/Coff0xc/sahara/internal/enterprise"
)

// Writer is a placement epoch, not a credential. Only the local coordinator
// installs it. Never infer an owner's identity from the current DB contents.
type Writer struct {
	Scope enterprise.EventScope `json:"scope"`
	Owner string                `json:"owner"`
	Term  int64                 `json:"term"`
}

type Control struct {
	Writer
	Target   string `json:"target,omitempty"`
	Revision int64  `json:"revision"`
	Plan     string `json:"plan,omitempty"`
	Trial    string `json:"trial,omitempty"`
	Rules    int64  `json:"rule_cursor"`
	Head     string `json:"edit_head"`
}

type Change struct {
	Operation string `json:"operation"`
	Expected  int64  `json:"expected_revision"`
	Action    string `json:"action"`
	Digest    string `json:"plan_sha256,omitempty"`
	Cursor    int64  `json:"rule_cursor,omitempty"`
}

type edit struct {
	Change
	Placement string `json:"placement,omitempty"`
	Proof     string `json:"proof,omitempty"`
}

type Cut struct {
	// ReceiptHead binds the accepted delivery epochs, independent of
	// the ingress journal. Compare with an independently retained cut.
	ReceiptHead string  `json:"receipt_head"`
	Control     Control `json:"control"`
	Summary     Summary `json:"summary"`
	Position    int64   `json:"position"`
	Epoch       int64   `json:"epoch"`
}

// WithWriter never mutates another replica's handle. A partially specified
// writer must not become a legacy, unbound writer.
func (l *Ledger) WithWriter(w Writer) (*Ledger, error) {
	if !validID(w.Owner) || w.Term < 1 || !w.Scope.Valid() {
		return nil, ErrFenced
	}
	next := *l
	next.writer = w
	return &next, nil
}

func editHash(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}
func validSHA(s string) bool {
	if len(s) != 64 || s != strings.ToLower(s) {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func (l *Ledger) readControl(ctx context.Context, tx *sql.Tx, s enterprise.EventScope) (Control, error) {
	var c Control
	c.Scope = s
	var latest string
	err := tx.QueryRowContext(ctx, `SELECT c.owner,c.term,c.target,c.revision,c.plan,c.trial,c.rules,c.head,COALESCE(e.result,'')
 FROM regional_control c LEFT JOIN regional_edits e ON e.site=c.site AND e.revision=c.revision JOIN regional_sites s ON c.site=s.site
 WHERE s.site=$1 AND s.home=$2 AND s.controlled=1`, partition(s), s.Binding.Key()).Scan(&c.Owner, &c.Term, &c.Target, &c.Revision, &c.Plan, &c.Trial, &c.Rules, &c.Head, &latest)
	if errors.Is(err, sql.ErrNoRows) {
		return Control{}, ErrFenced
	}
	if err != nil {
		return Control{}, err
	}
	encoded, err := json.Marshal(c)
	if err != nil || string(encoded) != latest || c.Plan != "" && !validSHA(c.Plan) || c.Trial != "" && !validSHA(c.Trial) || !validID(c.Owner) || c.Term < 1 || c.Revision < 1 || c.Rules < 0 || !validSHA(c.Head) || (c.Target != "" && (!validID(c.Target) || c.Target == c.Owner)) {
		return Control{}, ErrIntegrity
	}
	return c, nil
}

func (l *Ledger) verifyWriter(ctx context.Context, tx *sql.Tx, s enterprise.EventScope, controlled int64) (Control, error) {
	if controlled == 0 && l.writer == (Writer{}) {
		var bound bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM regional_control WHERE site=$1)", partition(s)).Scan(&bound); err != nil {
			return Control{}, err
		}
		if bound {
			return Control{}, ErrIntegrity
		}
		return Control{}, nil
	}
	if controlled != 1 || l.writer.Scope != s {
		return Control{}, ErrFenced
	}
	c, err := l.readControl(ctx, tx, s)
	if err != nil {
		return Control{}, err
	}
	if c.Writer != l.writer || c.Target != "" {
		return Control{}, ErrFenced
	}
	return c, nil
}

func lockSite(ctx context.Context, tx *sql.Tx, s enterprise.EventScope) (int64, error) {
	if !s.Valid() {
		return 0, enterprise.ErrScope
	}
	// First mutation serializes changes with Accept, Apply and all other owners.
	var flag int64
	err := tx.QueryRowContext(ctx, "UPDATE regional_sites SET seq=seq WHERE site=$1 AND home=$2 RETURNING controlled", partition(s), s.Binding.Key()).Scan(&flag)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrFenced
	}
	return flag, err
}

func (l *Ledger) lockWriter(ctx context.Context, tx *sql.Tx, s enterprise.EventScope) (Control, error) {
	flag, err := lockSite(ctx, tx, s)
	if err != nil {
		return Control{}, err
	}
	return l.verifyWriter(ctx, tx, s, flag)
}

func evolve(c Control, e edit) (Control, error) {
	if !validID(e.Operation) || e.Expected != c.Revision || c.Revision == math.MaxInt64 {
		return Control{}, ErrConflict
	}
	switch e.Action {
	case "bind":
		if c.Revision != 0 || !validID(e.Placement) || e.Proof != "" {
			return Control{}, ErrConflict
		}
		c.Owner = e.Placement
		c.Term = 1
	case "freeze":
		if !validID(e.Placement) || e.Placement == c.Owner || c.Target != "" || !validSHA(e.Proof) {
			return Control{}, ErrConflict
		}
		c.Target = e.Placement
	case "activate":
		if c.Term == math.MaxInt64 || c.Target == "" || e.Placement != c.Target || !validSHA(e.Proof) {
			return Control{}, ErrFenced
		}
		c.Owner, c.Target, c.Term = c.Target, "", c.Term+1
	default:
		if e.Proof != "" || e.Placement != "" || c.Target != "" || c.Term < 1 {
			return Control{}, ErrFenced
		}
		switch e.Action {
		case "trial":
			if c.Trial != "" || !validSHA(e.Digest) || e.Digest == c.Plan {
				return Control{}, ErrConflict
			}
			c.Trial = e.Digest
		case "promote", "rollback":
			if c.Trial == "" || c.Trial != e.Digest {
				return Control{}, ErrConflict
			}
			if e.Action == "promote" {
				c.Plan = c.Trial
			}
			c.Trial = ""
		case "rules":
			if c.Rules == math.MaxInt64 || e.Cursor != c.Rules+1 {
				return Control{}, ErrConflict
			}
			c.Rules = e.Cursor
		default:
			return Control{}, ErrConflict
		}
	}
	if (e.Action != "rules" && e.Cursor != 0) || (e.Action != "trial" && e.Action != "promote" && e.Action != "rollback" && e.Digest != "") {
		return Control{}, ErrConflict
	}
	c.Revision++
	c.Head = editHash(struct {
		After   Control
		Request edit
	}{c, e})
	return c, nil
}

func recordEdit(ctx context.Context, tx *sql.Tx, before Control, e edit) (Control, error) {
	c, err := evolve(before, e)
	if err != nil {
		return Control{}, err
	}
	site := partition(c.Scope)
	if e.Action == "bind" {
		if _, err = tx.ExecContext(ctx, `INSERT INTO regional_control(site,owner,term,target,revision,plan,trial,rules,head) VALUES($1,$2,1,'',0,'','',0,'')`, site, c.Owner); err != nil {
			return Control{}, err
		}
	}
	if e.Action == "bind" || e.Action == "freeze" || e.Action == "activate" {
		// Drop any unexpired worker at the same boundary as the owner transition.
		res, err := tx.ExecContext(ctx, `UPDATE regional_sites SET controlled=1,epoch=epoch+1,worker='',deadline_ms=0 WHERE site=$1 AND epoch<9223372036854775807`, site)
		if err != nil {
			return Control{}, err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return Control{}, ErrFenced
		}
	}
	res, err := tx.ExecContext(ctx, `UPDATE regional_control SET owner=$1,term=$2,target=$3,revision=$4,plan=$5,trial=$6,rules=$7,head=$8 WHERE site=$9 AND revision=$10`, c.Owner, c.Term, c.Target, c.Revision, c.Plan, c.Trial, c.Rules, c.Head, site, before.Revision)
	if err != nil {
		return Control{}, err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return Control{}, ErrConflict
	}
	request, _ := json.Marshal(e)
	result, _ := json.Marshal(c)
	if _, err = tx.ExecContext(ctx, "INSERT INTO regional_edits(site,revision,operation,request,result) VALUES($1,$2,$3,$4,$5)", site, c.Revision, e.Operation, string(request), string(result)); err != nil {
		return Control{}, err
	}
	return c, nil
}

// Enroll requires an explicit deployment bootstrap. Legacy and unpinned
// handles immediately lose all write paths for this site after this commit.
func (l *Ledger) Enroll(ctx context.Context, s enterprise.EventScope, owner, operation string) (Control, error) {
	if !s.Valid() || l.writer != (Writer{}) || !validID(owner) || !validID(operation) {
		return Control{}, ErrFenced
	}
	tx, err := l.begin(ctx, false)
	if err != nil {
		return Control{}, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "INSERT INTO regional_sites(site,home,seq,head) VALUES($1,$2,0,'') ON CONFLICT(site) DO NOTHING", partition(s), s.Binding.Key()); err != nil {
		return Control{}, err
	}
	flag, err := lockSite(ctx, tx, s)
	if err != nil {
		return Control{}, err
	}
	if flag != 0 {
		return Control{}, ErrConflict
	}
	c, err := recordEdit(ctx, tx, Control{Writer: Writer{Scope: s}}, edit{Change: Change{Operation: operation, Action: "bind"}, Placement: owner})
	if err != nil {
		return Control{}, err
	}
	if err = tx.Commit(); err != nil {
		return Control{}, err
	}
	return c, nil
}

func (l *Ledger) Current(ctx context.Context) (Control, error) {
	tx, err := l.begin(ctx, true)
	if err != nil {
		return Control{}, err
	}
	defer tx.Rollback()
	return l.verifyWriter(ctx, tx, l.writer.Scope, 1)
}

func (l *Ledger) Update(ctx context.Context, req Change) (Control, bool, error) {
	if req.Action != "rules" && req.Action != "trial" && req.Action != "promote" && req.Action != "rollback" {
		return Control{}, false, ErrConflict
	}
	tx, err := l.begin(ctx, false)
	if err != nil {
		return Control{}, false, err
	}
	defer tx.Rollback()
	c, err := l.lockWriter(ctx, tx, l.writer.Scope)
	if err != nil {
		return Control{}, false, err
	}
	var raw, prior string
	e := edit{Change: req}
	err = tx.QueryRowContext(ctx, "SELECT request,result FROM regional_edits WHERE site=$1 AND operation=$2", partition(c.Scope), req.Operation).Scan(&raw, &prior)
	if err == nil {
		encoded, _ := json.Marshal(e)
		if raw != string(encoded) {
			return Control{}, false, ErrConflict
		}
		var previous Control
		if json.Unmarshal([]byte(prior), &previous) != nil || previous.Revision != req.Expected+1 || previous.Scope != c.Scope || previous.Revision > c.Revision {
			return Control{}, false, ErrIntegrity
		}
		if err = verifyEdits(ctx, tx, c); err != nil {
			return Control{}, false, err
		}
		return previous, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Control{}, false, err
	}
	next, err := recordEdit(ctx, tx, c, e)
	if err != nil {
		return Control{}, false, err
	}
	if err = tx.Commit(); err != nil {
		return Control{}, false, err
	}
	return next, false, nil
}

func verifyEdits(ctx context.Context, tx *sql.Tx, c Control) error {
	rows, err := tx.QueryContext(ctx, "SELECT revision,operation,request,result FROM regional_edits WHERE site=$1 ORDER BY revision", partition(c.Scope))
	if err != nil {
		return err
	}
	defer rows.Close()
	prior := Control{Writer: Writer{Scope: c.Scope}}
	for rows.Next() {
		var n int64
		var id, raw, out string
		if err = rows.Scan(&n, &id, &raw, &out); err != nil {
			return err
		}
		var e edit
		if json.Unmarshal([]byte(raw), &e) != nil || e.Operation != id {
			return ErrIntegrity
		}
		next, err := evolve(prior, e)
		expected, _ := json.Marshal(next)
		request, _ := json.Marshal(e)
		if err != nil || next.Revision != n || string(expected) != out || string(request) != raw {
			return ErrIntegrity
		}
		prior = next
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if prior != c {
		return ErrIntegrity
	}
	return nil
}

// Snapshot covers the exact site being handed off. A failed check never
// produces a usable cut, even if counts and the latest heads alone agree.
func (l *Ledger) snapshot(ctx context.Context, tx *sql.Tx, s enterprise.EventScope) (Cut, error) {
	c, err := l.readControl(ctx, tx, s)
	if err != nil {
		return Cut{}, err
	}
	if err = verifyEdits(ctx, tx, c); err != nil {
		return Cut{}, err
	}
	cut := Cut{Control: c}
	cut.Summary, err = l.check(ctx, tx, s, &cut)
	if err != nil {
		return Cut{}, err
	}
	if !validSHA(cut.ReceiptHead) {
		return Cut{}, ErrIntegrity
	}
	return cut, nil
}

func (l *Ledger) Snapshot(ctx context.Context, s enterprise.EventScope) (Cut, error) {
	if !s.Valid() {
		return Cut{}, enterprise.ErrScope
	}
	tx, err := l.begin(ctx, true)
	if err != nil {
		return Cut{}, err
	}
	defer tx.Rollback()
	return l.snapshot(ctx, tx, s)
}

// Freeze is a compare-and-stop operation. Outstanding local work is carried
// to the new owner at the checked position. Do not infer fencing from a timeout.
func (l *Ledger) Freeze(ctx context.Context, expected Cut, target, operation string) (Cut, error) {
	if expected.Control.Writer != l.writer || expected.Control.Target != "" {
		return Cut{}, ErrFenced
	}
	return l.transition(ctx, expected, "freeze", target, operation, "")
}

// Activate may be called only by the trusted local coordinator after the
// external fence is independently verified. The evidence identifier records
// that decision. It cannot fence another database or prove quorum on its own.
func (l *Ledger) Activate(ctx context.Context, expected Cut, target, operation, evidence string) (Cut, error) {
	if l.writer != (Writer{}) || !validID(evidence) || expected.Control.Target != target || !validID(target) {
		return Cut{}, ErrFenced
	}
	return l.transition(ctx, expected, "activate", target, operation, evidence)
}

func (l *Ledger) transition(ctx context.Context, expected Cut, action, target, operation, proof string) (Cut, error) {
	tx, err := l.begin(ctx, false)
	if err != nil {
		return Cut{}, err
	}
	defer tx.Rollback()
	s := expected.Control.Scope
	if _, err = l.lockWriterForCut(ctx, tx, s, expected); err != nil {
		return Cut{}, err
	}
	e := edit{Change: Change{Operation: operation, Action: action, Expected: expected.Control.Revision}, Placement: target, Proof: editHash(struct {
		Cut      Cut
		Evidence string
	}{expected, proof})}
	if _, err = recordEdit(ctx, tx, expected.Control, e); err != nil {
		return Cut{}, err
	}
	result, err := l.snapshot(ctx, tx, s)
	if err != nil {
		return Cut{}, err
	}
	if err = tx.Commit(); err != nil {
		return Cut{}, err
	}
	return result, nil
}
func (l *Ledger) lockWriterForCut(ctx context.Context, tx *sql.Tx, s enterprise.EventScope, expected Cut) (Cut, error) {
	if _, err := lockSite(ctx, tx, s); err != nil {
		return Cut{}, err
	}
	cut, err := l.snapshot(ctx, tx, s)
	if err != nil {
		return Cut{}, err
	}
	if cut != expected {
		return Cut{}, ErrConflict
	}
	return cut, nil
}
