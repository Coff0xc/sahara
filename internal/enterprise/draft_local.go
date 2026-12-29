package enterprise

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

const modelRanker = "local-ranking-v1"

// An administrator assigns this local alias to one independently checked
// model revision. The configured revision is a pin, not runtime attestation.
type DraftModel struct {
	Name     string `json:"name"`
	Revision string `json:"revision_sha256"`
	Port     int    `json:"port"`
	Enabled  bool   `json:"enabled"`
}

func (m *DraftModel) valid() bool {
	return m == nil || validID(m.Name) && m.Port >= 1 && m.Port <= 65535 && calendarDigest(m.Revision) && m.Revision != strings.Repeat("0", 64)
}

type ModelAllowance struct {
	Reserved       int   `json:"reserved"`
	ReservedMicros int64 `json:"reserved_micros"`
	Remaining      int   `json:"remaining"`
}

func (l *DraftLab) allowance(history []DraftAudit) (*ModelAllowance, error) {
	if l.guard.Local == nil {
		return nil, nil
	}
	a := &ModelAllowance{}
	for _, row := range history {
		if row.Calendar != l.calendar.SHA256 {
			continue
		}
		if row.Result == "reserved" {
			if (row.Action != "model_draft" && row.Action != "model_remediation") || row.Reserved < 1 || row.Reserved > 100 ||
				row.ReservedMicros < 0 || row.ReservedMicros > 100000000 || !calendarDigest(row.ModelRevision) {
				return nil, ErrDraft
			}
			a.Reserved += row.Reserved
			a.ReservedMicros += row.ReservedMicros
		}
	}
	a.Remaining = max(0, l.guard.MaxCalls-a.Reserved)
	if a.ReservedMicros > l.guard.MaxMicros {
		a.Remaining = 0
	} else if l.guard.UnitMicros > 0 {
		a.Remaining = min(a.Remaining, int((l.guard.MaxMicros-a.ReservedMicros)/l.guard.UnitMicros))
	}
	return a, nil
}

func (l *DraftLab) modelEnabled(at time.Time, auto bool) bool {
	g, pin, err := draftAuthority(l.dir, l.calendar, at)
	return err == nil && pin == l.policy && g.Local != nil && g.Local.Enabled && (!auto || g.Automatic)
}

// Reserve before contacting the local service. A crash, a failed response
// or a repeated CLI invocation cannot reclaim a possibly spent allowance.
func (l *DraftLab) reserveModel(ctx context.Context, now time.Time, target, action string, requested int) (int, error) {
	if l.guard.Local == nil || !l.guard.Local.Enabled || l.recheck(now, false) != nil {
		return 0, ErrPolicy
	}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	history, err := draftRecords(ctx, tx)
	if err != nil {
		return 0, err
	}
	allowance, err := l.allowance(history)
	if err != nil {
		return 0, err
	}
	count := min(requested, allowance.Remaining)
	if !l.modelEnabled(now, action == "model_remediation") {
		return 0, ErrPolicy
	}
	if count == 0 {
		return 0, nil
	}
	if len(history) >= 4095 {
		return 0, ErrDraft
	}
	op := digest(struct {
		Policy, Target, Action string
		Count, Start           int
	}{l.policy, target, action, count, allowance.Reserved})
	row := DraftAudit{At: now.Unix(), Actor: l.guard.Publisher.ID, Policy: l.policy, Calendar: l.calendar.SHA256,
		Operation: op, Target: target, Action: action, Result: "reserved", Reserved: count,
		ReservedMicros: int64(count) * l.guard.UnitMicros, ModelRevision: l.guard.Local.Revision}
	if err = appendDraftAudit(ctx, tx, history, row); err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	return count, nil
}

// LocalRanker only receives the applicable synthetic prompt OR the closed
// list of approved actions. The lab never uses the provider as a renderer.
type LocalRanker func(context.Context, DraftModel, time.Duration, *DraftPrompt, []string) (string, error)

func (l *DraftLab) ProposeLocal(ctx context.Context, now time.Time, rank LocalRanker) (DraftEntry, error) {
	return l.ProposeLocalLimit(ctx, now, 100, rank)
}

// ProposeLocalLimit leaves part of the shared budget for later operations.
// The full set of typed documents is always rendered, even with a small limit.
func (l *DraftLab) ProposeLocalLimit(ctx context.Context, now time.Time, limit int, rank LocalRanker) (DraftEntry, error) {
	if rank == nil || limit < 1 || limit > 100 {
		return DraftEntry{}, ErrDraft
	}
	started := time.Now()
	n, err := l.reserveModel(ctx, now, l.calendar.SHA256, "model_draft", limit)
	if err != nil {
		return DraftEntry{}, err
	}
	g := l.guard
	g.MaxCalls = n
	pick := func(ctx context.Context, p DraftPrompt) ([]byte, error) {
		if !l.modelEnabled(now.Add(time.Since(started)), false) {
			return nil, ErrPolicy
		}
		choice, err := rank(ctx, *g.Local, time.Duration(g.TimeoutMS)*time.Millisecond, &p, []string{"summary", "cross_check"})
		if err != nil {
			return nil, err
		}
		return json.Marshal(DraftChoice{DraftPrompt: p, Purpose: choice})
	}
	b, err := makeDraft(ctx, l.calendar, g, l.policy, pick)
	if err != nil {
		return DraftEntry{}, err
	}
	b.Generator = modelRanker
	b.ModelRevision = g.Local.Revision
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return DraftEntry{}, err
	}
	defer tx.Rollback()
	return l.storeDraft(ctx, tx, b, now, started)
}

func (l *DraftLab) PreviewLocalRemediation(ctx context.Context, now time.Time, sha string, rank LocalRanker) (RemediationPreview, error) {
	if rank == nil || l.guard.Local == nil {
		return RemediationPreview{}, ErrPolicy
	}
	started := time.Now()
	at := func() time.Time { return now.Add(time.Since(started)) }
	// A durable manual proposal remains usable when the model or budget fails.
	manual, err := l.PreviewRemediation(ctx, now, sha, nil)
	if err != nil || len(manual.Plan.Options) < 2 || !l.modelEnabled(at(), true) {
		return manual, err
	}
	n, err := l.reserveModel(ctx, at(), manual.Operation, "model_remediation", 1)
	if err != nil {
		return RemediationPreview{}, err
	}
	if n == 0 {
		return manual, nil
	}
	if !l.modelEnabled(at(), true) {
		return manual, nil
	}
	// Never hold the SQLite writer while waiting for the local service.
	raw, source := callLocal(ctx, l.guard.TimeoutMS, func(child context.Context) ([]byte, error) {
		selected, err := rank(child, *l.guard.Local, time.Duration(l.guard.TimeoutMS)*time.Millisecond, nil, slices.Clone(manual.Plan.Options))
		if err != nil {
			return nil, err
		}
		return json.Marshal(struct {
			Action string `json:"action"`
		}{selected})
	})
	if ctx.Err() != nil {
		return RemediationPreview{}, ctx.Err()
	}
	if !l.modelEnabled(at(), true) {
		return manual, nil
	}
	pick := func(context.Context, []string) ([]byte, error) {
		if source == "timeout" {
			return nil, context.DeadlineExceeded
		}
		if source != "selector" {
			return nil, errors.New("local selection unavailable")
		}
		return raw, nil
	}
	return l.previewRemediation(ctx, at(), sha, pick, &manual.Plan)
}
