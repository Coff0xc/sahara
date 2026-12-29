package enterprise

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func approvedDraft(t *testing.T, lab *DraftLab, now time.Time) string {
	t.Helper()
	item, err := lab.Propose(t.Context(), now, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = lab.PreviewRemediation(t.Context(), now, item.SHA, nil); !errors.Is(err, ErrDraft) {
		t.Fatal("pending plan", err)
	}
	labReview(t, lab, now, "approve", item.SHA)
	if _, err = lab.ReviewDraft(t.Context(), now, "approve", item.SHA, DraftEdit{}); err != nil {
		t.Fatal(err)
	}
	return item.SHA
}

func firstAction(_ context.Context, options []string) ([]byte, error) {
	return json.Marshal(map[string]string{"action": options[0]})
}

func planFor(t *testing.T, l *DraftLab, now time.Time, sha, want string) string {
	t.Helper()
	preview, err := l.PreviewRemediation(t.Context(), now, sha, firstAction)
	if err != nil || preview.Plan.Action != want || (want != "") != calendarDigest(preview.Operation) {
		t.Fatal(want, preview, err)
	}
	return preview.Operation
}

func expectResult(t *testing.T, l *DraftLab, now time.Time, op string, manual bool, want string) RemediationReceipt {
	t.Helper()
	receipt, err := l.ApplyRemediation(t.Context(), now, op, manual)
	if err != nil || receipt.Result != want {
		t.Fatal(want, receipt, err)
	}
	return receipt
}

func TestRemediationExactlyOnceAndSwitch(t *testing.T) {
	l, now := newDraftSite(t, nil)
	ctx := t.Context()
	sha := approvedDraft(t, l, now)
	op := planFor(t, l, now, sha, "retry_sync")
	if op != planFor(t, l, now, sha, "retry_sync") {
		t.Fatal("duplicate preview changed")
	}
	expectResult(t, l, now, op, false, "approval_required")
	labReview(t, l, now, "apply", op)
	other, err := OpenDraftLab(ctx, l.dir, l.calendar.Binding, now)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	start := time.Now()
	var wg sync.WaitGroup
	results := make(chan string, 12)
	for i := range 12 {
		wg.Go(func() {
			db := []*DraftLab{l, other}[i%2]
			receipt, err := db.ApplyRemediation(ctx, now, op, false)
			if err != nil {
				t.Error(err)
				return
			}
			results <- receipt.Result
		})
	}
	wg.Wait()
	close(results)
	counts := map[string]int{}
	for r := range results {
		counts[r]++
	}
	if counts["applied"] != 1 || counts["duplicate"] != 11 {
		t.Fatal(counts)
	}
	t.Logf("synthetic concurrent_requests=12 committed=%d duplicate=%d elapsed_us=%d", counts["applied"], counts["duplicate"], time.Since(start).Microseconds())
	for _, action := range []string{"rebuild_index", "activate_package"} {
		op = planFor(t, l, now, sha, action)
		labReview(t, l, now, "apply", op)
		r := expectResult(t, l, now, op, false, "applied")
		if r.Observed == nil || !r.Observed.Copied || !r.Observed.Indexed || action == "activate_package" && r.Observed.Active != sha {
			t.Fatal("derived state", r)
		}
	}
	planFor(t, l, now, sha, "")
	q, err := other.DraftQueue(ctx, now)
	if err != nil || remediationGeneration(q.History) != 3 {
		t.Fatal(q, err)
	}
	for _, a := range q.History {
		if a.Result == "applied" && (a.Approval == "" || a.Decision != "apply" || !calendarDigest(a.ReviewSHA) || a.Policy != q.Policy || a.Target != sha || a.Actor == a.Reviewer || a.Duration <= 0) {
			t.Fatal(a)
		}
	}
	if _, err = l.db.Exec("UPDATE lab_audit SET hash='invalid' WHERE seq=1"); err != nil {
		t.Fatal(err)
	}
	if _, err = other.DraftQueue(ctx, now); err == nil {
		t.Fatal("corrupt audit accepted")
	}
}

func TestRemediationDisabledInvalidAndManual(t *testing.T) {
	l, now := newDraftSite(t, func(g *DraftAuthority) { g.TimeoutMS = 150 })
	sha := approvedDraft(t, l, now)
	for _, tc := range []struct {
		source   string
		selector RemediationSelector
	}{
		{"disabled", nil},
		{"offline", func(context.Context, []string) ([]byte, error) { return nil, errors.New("offline") }},
		{"timeout", func(ctx context.Context, _ []string) ([]byte, error) { <-ctx.Done(); return nil, ctx.Err() }},
		{"invalid", func(context.Context, []string) ([]byte, error) { return []byte(`{"action":"delete_evidence"}`), nil }},
		{"invalid", func(context.Context, []string) ([]byte, error) {
			return []byte(`{"action":"retry_sync","network":"external"}`), nil
		}},
	} {
		p, err := l.PreviewRemediation(t.Context(), now, sha, tc.selector)
		if err != nil || p.Plan.Source != tc.source || !p.Plan.ManualOnly {
			t.Fatal(tc.source, p, err)
		}
		labReview(t, l, now, "apply", p.Operation)
		expectResult(t, l, now, p.Operation, false, "automatic_stopped")
	}
	op := planFor(t, l, now, sha, "retry_sync")
	labReview(t, l, now, "apply", op)
	paused := l.guard
	paused.Automatic = false
	labWrite(t, l.dir, "sahara-ai-authority.json", paused)
	pausedPlan, err := l.PreviewRemediation(t.Context(), now, sha, func(context.Context, []string) ([]byte, error) {
		t.Error("selector called while paused")
		return nil, ErrDraft
	})
	if err != nil || !pausedPlan.Plan.ManualOnly || pausedPlan.Plan.Source != "disabled" {
		t.Fatal("pause", err)
	}
	expectResult(t, l, now, op, false, "automatic_stopped")
	expectResult(t, l, now, op, true, "approval_required")
	var n int
	if l.db.QueryRow("SELECT count(*) FROM lab_copy").Scan(&n) != nil || n != 0 {
		t.Fatal("unapproved effect")
	}
	labReview(t, l, now, "manual", op)
	expectResult(t, l, now, op, true, "applied")
	if err := os.Remove(filepath.Join(l.dir, "sahara-ai-policy.json")); err != nil {
		t.Fatal(err)
	}
	expectResult(t, l, now, op, true, "authorization_changed")
}

func TestRemediationFailedAttemptCooldownAndBudget(t *testing.T) {
	l, now := newDraftSite(t, func(g *DraftAuthority) {
		g.Allowed = []string{"rebuild_index", "retry_sync"}
		g.Operations = 2
		g.Cooldown = 5
	})
	sha := approvedDraft(t, l, now)
	op := planFor(t, l, now, sha, "rebuild_index")
	labReview(t, l, now, "apply", op)
	if _, err := l.db.Exec("CREATE TRIGGER lab_stop BEFORE INSERT ON lab_index WHEN NEW.ordinal=5 BEGIN SELECT RAISE(ABORT,'lab'); END"); err != nil {
		t.Fatal(err)
	}
	expectResult(t, l, now, op, false, "failed")
	var n int
	if l.db.QueryRow("SELECT count(*) FROM lab_index").Scan(&n) != nil || n != 0 {
		t.Fatal("partial index")
	}
	if _, err := l.db.Exec("DROP TRIGGER lab_stop"); err != nil {
		t.Fatal(err)
	}
	expectResult(t, l, now, op, false, "cooldown")
	now = now.Add(6 * time.Second)
	expectResult(t, l, now, op, false, "applied")
	next := planFor(t, l, now, sha, "retry_sync")
	labReview(t, l, now, "apply", next)
	expectResult(t, l, now, next, false, "budget_exhausted")
	expectResult(t, l, now.Add(31*time.Minute), next, false, "approval_required")
}

func TestRemediationAuditRollbackRetryAndScope(t *testing.T) {
	l, now := newDraftSite(t, func(g *DraftAuthority) { g.Retries = 0 })
	sha := approvedDraft(t, l, now)
	op := planFor(t, l, now, sha, "retry_sync")
	labReview(t, l, now, "apply", op)
	if _, err := l.db.Exec("CREATE TRIGGER stop_audit BEFORE INSERT ON lab_audit BEGIN SELECT RAISE(ABORT,'lab'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err := l.ApplyRemediation(t.Context(), now, op, false); err == nil {
		t.Fatal("missing audit accepted")
	}
	var n int
	if l.db.QueryRow("SELECT count(*) FROM lab_copy").Scan(&n) != nil || n != 0 {
		t.Fatal("unaudited effect")
	}
	if _, err := l.db.Exec("DROP TRIGGER stop_audit; CREATE TRIGGER stop_copy BEFORE INSERT ON lab_copy BEGIN SELECT RAISE(ABORT,'lab'); END"); err != nil {
		t.Fatal(err)
	}
	expectResult(t, l, now, op, false, "failed")
	expectResult(t, l, now, op, false, "retry_exhausted")
	manual, err := l.PreviewRemediation(t.Context(), now, sha, nil)
	if err != nil {
		t.Fatal(err)
	}
	labReview(t, l, now, "manual", manual.Operation)
	expectResult(t, l, now, manual.Operation, true, "retry_exhausted")
	bad := l.guard
	bad.Binding.Site = "other"
	labWrite(t, l.dir, "sahara-ai-authority.json", bad)
	expectResult(t, l, now, op, false, "authorization_changed")
	if _, err := OpenDraftLab(t.Context(), l.dir, l.calendar.Binding, now); !errors.Is(err, ErrPolicy) {
		t.Fatal("wrong scope", err)
	}
}

func TestRemediationSwitchBackAndStalePlan(t *testing.T) {
	l, now := newDraftSite(t, func(g *DraftAuthority) { g.Operations = 7 })
	previous := approvedDraft(t, l, now)
	candidate, err := l.Propose(t.Context(), now, draftFixtureSelector)
	if err != nil || candidate.SHA == previous {
		t.Fatal(err)
	}
	labReview(t, l, now, "approve", candidate.SHA)
	if _, err = l.ReviewDraft(t.Context(), now, "approve", candidate.SHA, DraftEdit{}); err != nil {
		t.Fatal(err)
	}
	stale := planFor(t, l, now, candidate.SHA, "retry_sync")
	for i, sha := range []string{previous, candidate.SHA, previous} {
		steps := []string{"retry_sync", "rebuild_index", "activate_package"}
		if i == 2 {
			steps = steps[2:]
		}
		for _, step := range steps {
			op := planFor(t, l, now, sha, step)
			labReview(t, l, now, "apply", op)
			receipt := expectResult(t, l, now, op, false, "applied")
			if step == "activate_package" && (receipt.Observed == nil || receipt.Observed.Active != sha) {
				t.Fatal(receipt)
			}
		}
		if i == 0 {
			labReview(t, l, now, "apply", stale)
			expectResult(t, l, now, stale, false, "stale")
		}
	}
	planFor(t, l, now, previous, "")
}

func TestRemediationNoUnplannedSync(t *testing.T) {
	l, now := newDraftSite(t, func(g *DraftAuthority) { g.Allowed = []string{"rebuild_index"} })
	sha := approvedDraft(t, l, now)
	config := l.guard
	config.Allowed = []string{"retry_sync"}
	labWrite(t, l.dir, "sahara-ai-authority.json", config)
	reopened, err := OpenDraftLab(t.Context(), l.dir, l.calendar.Binding, now)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	preview, err := reopened.PreviewRemediation(t.Context(), now, sha, firstAction)
	if err != nil || preview.Operation != "" || preview.Plan.Health.SyncPlanned {
		t.Fatal("new permission created an unplanned sync", err)
	}
}
