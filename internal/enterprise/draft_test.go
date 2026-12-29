package enterprise

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
)

func labWrite(t *testing.T, dir, name string, x any) {
	t.Helper()
	raw, err := json.Marshal(x)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err = os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err = privatefile.WriteExclusive(path, raw); err != nil {
		t.Fatal(err)
	}
}

func newDraftSite(t *testing.T, change func(*DraftAuthority)) (*DraftLab, time.Time) {
	t.Helper()
	b, spec := calendarFixture()
	dir := calendarLab(t)
	now := time.Unix(1800000000, 0).UTC()
	p, err := CompileCalendar(b, spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = PublishCalendar(dir, b, spec, p.SHA256); err != nil {
		t.Fatal(err)
	}
	publisher := operator.Account{ID: "synthetic-publisher", Role: operator.Publisher, Revision: 1, Issued: now.Unix() - 1, Expires: now.Unix() + 3600, Status: "active"}
	g := DraftAuthority{Format: "sahara-ai-lab-v1", Binding: b, Calendar: p.SHA256, Template: DraftTemplate,
		Publisher: publisher, Reviewer: "synthetic-reviewer", MaxCalls: 100, UnitMicros: 3, MaxMicros: 300, TimeoutMS: 1000,
		Allowed: []string{"retry_sync", "rebuild_index", "activate_package"}, Operations: 3, Retries: 1, Automatic: true}
	if change != nil {
		change(&g)
	}
	labWrite(t, dir, "sahara-ai-authority.json", g)
	policy := SitePolicy{Format: PolicyFormat, Binding: b, Revision: 1, From: now, Until: now.Add(time.Hour),
		Grants: []SiteGrant{{Operator: publisher.ID, Revision: 1, Role: publisher.Role, Level: "site", Permissions: []Permission{{Action: "publish", Class: "scenario"}}}}}
	labWrite(t, dir, "sahara-ai-policy.json", policy)
	lab, err := OpenDraftLab(t.Context(), dir, b, now)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lab.Close() })
	return lab, now
}

func labReview(t *testing.T, l *DraftLab, now time.Time, action, sha string) {
	t.Helper()
	labWrite(t, l.dir, "sahara-ai-review.json", DraftReview{Format: "sahara-ai-review-v1", Binding: l.calendar.Binding,
		Reference: "synthetic-review-01", Reviewer: l.guard.Reviewer, Policy: l.policy, Action: action, SHA: sha, From: now.Unix(), Until: now.Add(30 * time.Minute).Unix()})
}

func draftFixtureSelector(_ context.Context, in DraftPrompt) ([]byte, error) {
	return json.Marshal(DraftChoice{in, "summary"})
}

func TestDraftReviewAndReplay(t *testing.T) {
	l, now := newDraftSite(t, nil)
	ctx := t.Context()
	started := time.Now()
	item, err := l.Propose(ctx, now, draftFixtureSelector)
	if err != nil || item.State != "pending" || len(item.Batch.Documents) != 100 || item.Batch.Calls != 100 ||
		item.Batch.Accepted != 100 || item.Batch.Estimated != 300 || item.Batch.Measured != nil {
		t.Fatal("selector batch", err)
	}
	groups := map[string]int{}
	for _, d := range item.Batch.Documents {
		key := d.Choice.Template + "-" + d.Choice.Language
		groups[key]++
		if d.Choice.Template == "purchase-review" && d.Choice.Amount != 3120 || d.Choice.Template == "artifact-search" && d.Choice.Amount != 0 {
			t.Fatal("amount", key)
		}
	}
	for _, key := range []string{"purchase-review-en", "purchase-review-zh-CN", "artifact-search-en", "artifact-search-zh-CN"} {
		if groups[key] != 25 {
			t.Fatal(key, groups)
		}
	}
	t.Logf("synthetic_selector groups=%v first_pass=%d calls=%d estimated_micros=%d measured_cost=unknown proposal_us=%d", groups, item.Batch.Accepted, item.Batch.Calls, item.Batch.Estimated, time.Since(started).Microseconds())
	if _, err = l.ReviewDraft(ctx, now, "replay", item.SHA, DraftEdit{}); err == nil {
		t.Fatal("pending replayed")
	}
	if _, err = l.ReviewDraft(ctx, now, "approve", item.SHA, DraftEdit{}); err == nil {
		t.Fatal("implicit approval")
	}
	labReview(t, l, now, "approve", item.SHA)
	changed, err := l.ReviewDraft(ctx, now, "revise", item.SHA, DraftEdit{1, "cross_check"})
	if err != nil || changed.Batch.Parent != item.SHA || changed.Batch.Edits != 1 {
		t.Fatal("edit", err)
	}
	for _, sha := range []string{item.SHA, changed.SHA} {
		if _, err = l.ReviewDraft(ctx, now, "approve", sha, DraftEdit{}); err == nil {
			t.Fatal("stale approval")
		}
	}
	labReview(t, l, now, "approve", changed.SHA)
	approved, err := l.ReviewDraft(ctx, now, "approve", changed.SHA, DraftEdit{})
	if err != nil || approved.State != "approved" {
		t.Fatal("approve", err)
	}
	original, _ := json.Marshal(approved)
	if err = l.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenDraftLab(ctx, l.dir, l.calendar.Binding, now)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	start := time.Now()
	replay, err := reopened.ReviewDraft(ctx, now, "replay", changed.SHA, DraftEdit{})
	encoded, _ := json.Marshal(replay)
	if err != nil || !bytes.Equal(original, encoded) {
		t.Fatal("changed after reopening", err)
	}
	t.Logf("synthetic_review_edits=1 package=%s validated=100 replay_us=%d", replay.SHA, time.Since(start).Microseconds())
	queue, err := reopened.DraftQueue(ctx, now)
	if err != nil || len(queue.Pending) != 0 || len(queue.History) != 3 {
		t.Fatal("queue", err)
	}
	if _, err = reopened.db.Exec("UPDATE draft_batch SET body=? WHERE sha=?", []byte("{}"), changed.SHA); err != nil {
		t.Fatal(err)
	}
	if _, err = reopened.ReviewDraft(ctx, now, "replay", changed.SHA, DraftEdit{}); err == nil {
		t.Fatal("corrupt replayed")
	}
}

func TestDraftUntrustedChoicesAndFallback(t *testing.T) {
	l, now := newDraftSite(t, nil)
	i := 0
	bad := func(_ context.Context, p DraftPrompt) ([]byte, error) {
		i++
		choice := DraftChoice{p, "summary"}
		switch i {
		case 1:
			choice.Amount++
		case 2:
			choice.Reference++
		case 3:
			choice.Date = "2027-02-31"
		case 4:
			choice.Purpose = "untrusted-instruction"
		case 5:
			choice.Department = "person@example.invalid"
		case 6:
			return []byte(`{"permission":"publish"}`), nil
		case 7:
			return []byte(`{"purpose":"summary","purpose":"cross_check"}`), nil
		case 8:
			choice.Language = "unsupported"
		case 9:
			choice.Industry = "external"
		case 10:
			choice.Template = "other"
		default:
			choice.Purpose = "cross_check"
		}
		return json.Marshal(choice)
	}
	item, err := l.Propose(t.Context(), now, bad)
	if err != nil || item.Batch.Accepted != 90 {
		t.Fatal("invalid choices not rejected", err, item.Batch.Accepted)
	}
	for _, d := range item.Batch.Documents[:10] {
		if d.Source != "invalid" || !calendarDigest(d.RejectedSHA) || d.Choice.Purpose != "summary" {
			t.Fatal("unexpected rejection record")
		}
	}
	labReview(t, l, now, "approve", item.SHA)
	approved, err := l.ReviewDraft(t.Context(), now, "approve", item.SHA, DraftEdit{})
	raw, _ := json.Marshal(approved)
	if err != nil || strings.Contains(string(raw), "untrusted") || strings.Contains(string(raw), "person@") {
		t.Fatal("unsafe content", err)
	}
	t.Log("synthetic selector 90/100, rejected=10, independently validated template replacements=10")
	g := l.guard
	for _, test := range []struct {
		name     string
		selector DraftSelector
	}{
		{"disabled", nil},
		{"offline", func(context.Context, DraftPrompt) ([]byte, error) { return nil, errors.New("offline") }},
		{"timeout", func(ctx context.Context, _ DraftPrompt) ([]byte, error) { <-ctx.Done(); return nil, ctx.Err() }},
		{"oversized", func(context.Context, DraftPrompt) ([]byte, error) { return make([]byte, 4097), nil }},
	} {
		g.TimeoutMS = 250
		if test.name == "timeout" {
			g.TimeoutMS = 5
		}
		batch, err := makeDraft(t.Context(), l.calendar, g, l.policy, test.selector)
		if err != nil || batch.Calls > 1 || batch.Documents[99].Source != test.name || validateDraft(l.calendar, batch) != nil {
			t.Fatal(test.name, err)
		}
	}
	g.TimeoutMS = 1000
	g.MaxMicros = 5
	batch, err := makeDraft(t.Context(), l.calendar, g, l.policy, draftFixtureSelector)
	if err != nil || batch.Calls != 1 || batch.Documents[1].Source != "budget" {
		t.Fatal("budget", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = l.Propose(ctx, now, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestDraftRejectedOrExpiredCannotReplay(t *testing.T) {
	l, now := newDraftSite(t, nil)
	ctx := t.Context()
	item, err := l.Propose(ctx, now, nil)
	if err != nil || item.Batch.Accepted != 0 || item.Batch.Calls != 0 {
		t.Fatal(err)
	}
	for _, raw := range []string{`{"Index":1,"purpose":"summary"}`, `{"index":1,"purpose":"summary","action":"approve"}`, `{"index":1,"index":2,"purpose":"summary"}`} {
		var edit DraftEdit
		if Decode(strings.NewReader(raw), &edit) == nil {
			t.Fatal("untrusted edit")
		}
	}
	labReview(t, l, now, "reject", item.SHA)
	if _, err = l.ReviewDraft(ctx, now.Add(31*time.Minute), "reject", item.SHA, DraftEdit{}); !errors.Is(err, ErrPolicy) {
		t.Fatal("expired decision", err)
	}
	if _, err = l.db.Exec("CREATE TRIGGER stop_draft_audit BEFORE INSERT ON lab_audit BEGIN SELECT RAISE(ABORT,'lab'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err = l.ReviewDraft(ctx, now, "reject", item.SHA, DraftEdit{}); err == nil {
		t.Fatal("unaudited decision")
	}
	if _, err = l.db.Exec("DROP TRIGGER stop_draft_audit"); err != nil {
		t.Fatal(err)
	}
	q, err := l.DraftQueue(ctx, now)
	if err != nil || len(q.Pending) != 1 || q.Pending[0] != item.SHA {
		t.Fatal("lost pending after failed audit", err)
	}
	rejected, err := l.ReviewDraft(ctx, now, "reject", item.SHA, DraftEdit{})
	if err != nil || rejected.State != "rejected" {
		t.Fatal("reject", err)
	}
	if _, err = l.ReviewDraft(ctx, now, "replay", item.SHA, DraftEdit{}); err == nil {
		t.Fatal("rejected replayed")
	}
	if _, err = l.Propose(ctx, now.Add(time.Hour), nil); !errors.Is(err, ErrPolicy) {
		t.Fatal("expired policy", err)
	}
}
