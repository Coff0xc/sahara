package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/fernet"
	"github.com/Coff0xc/sahara/internal/insider"
	"github.com/Coff0xc/sahara/internal/model"
)

func reviewQueue(t *testing.T) (*AgentOutbox, config.Config) {
	t.Helper()
	cfg := config.Defaults()
	cfg.StateDir = filepath.Join(t.TempDir(), "review")
	cfg.NodeID = "local"
	cfg.SensorID = "local-agent"
	cfg.SensorToken = strings.Repeat("t", 40)
	cfg.PrivacyKey = strings.Repeat("p", 40)
	cfg.PersonaSeed = strings.Repeat("a", 64)
	cfg.ControlURL = "http://127.0.0.1:1"
	cfg.ControlAllowHTTP = true
	cfg.SpoolLimit = 10
	var err error
	cfg.EvidenceKey, err = fernet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	q, err := OpenAgentOutbox(t.Context(), filepath.Join(cfg.StateDir, "agent-outbox.db"), cfg.SpoolLimit)
	if err != nil {
		t.Fatal(err)
	}
	q.BindAgent(cfg)
	t.Cleanup(func() { q.Close() })
	return q, cfg
}

func rejectForTest(t *testing.T, q *AgentOutbox, a insider.Action, reason string, uncertain bool) {
	t.Helper()
	ctx := t.Context()
	if err := q.Put(ctx, a); err != nil {
		t.Fatal(err)
	}
	if uncertain {
		if _, err := q.BeginDispatch(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	d, err := q.BeginDispatch(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if err = q.RejectDispatch(ctx, d, reason); err != nil {
		t.Fatal(err)
	}
}

func TestAgentDeadSummaryStrictJSONAndBoundaries(t *testing.T) {
	o, _ := reviewQueue(t)
	now := time.Unix(2000000000, 0)
	reasons := []string{"control_400", "control_409", "control_422", "stored_payload_invalid", "private-fixture", "other"}
	for i, d := range []int{0, 3599, 3600, 86399, 86400, -1} {
		if _, err := o.DB.Exec("INSERT INTO agent_deadletter VALUES(?,?,?,?,?)", fmt.Sprint(i), "private-fixture", reasons[i], 1, now.Unix()-int64(d)); err != nil {
			t.Fatal(err)
		}
	}
	want := AgentDeadSummary{Total: 6, Limit: 10, Invalid: 1, Control400: 1, Control409: 1, Control422: 1, Other: 2, UnderHour: 2, UnderDay: 2, Older: 1, UnknownAge: 1}
	s, err := o.DeadSummary(t.Context(), now)
	if err != nil || s != want || !s.Valid() {
		t.Fatal(s, err)
	}
	b, _ := json.Marshal(s)
	var got AgentDeadSummary
	if json.Unmarshal(b, &got) != nil || got != want {
		t.Fatal("valid summary rejected")
	}
	b, _ = json.Marshal(AgentDeadSummary{Limit: 10})
	for _, replace := range []string{"", `"TOTAL":0,`, `"total":null,`, `"total":"0",`, `"total":0.0,`, `"total":false,`, `"total":0,"extra":0,`, `"total":0,"total":0,`, `"unknown":0,`} {
		bad := strings.Replace(string(b), `"total":0,`, replace, 1)
		if json.Unmarshal([]byte(bad), &got) == nil || got != want {
			t.Fatal("invalid summary accepted or changed previous report")
		}
	}
	for _, bad := range []AgentDeadSummary{{Limit: -1}, {Limit: 100001}, {Limit: 10, Total: 1}, {Limit: 10, Invalid: -1, Other: 1}, {Limit: 10, Total: 1, Invalid: 1, Older: 2}} {
		if bad.Valid() {
			t.Fatal("invalid totals")
		}
	}
}

func TestAgentDeadReviewReadOnlyAndSingleCommit(t *testing.T) {
	q, cfg := reviewQueue(t)
	ctx := t.Context()
	if _, err := q.DB.Exec("INSERT INTO agent_deadletter VALUES('oversized',zeroblob(1048577),'other',1,2)"); err != nil {
		t.Fatal(err)
	}
	rejectForTest(t, q, testAgentAction(), "control_409", false)
	ro, err := OpenAgentReview(ctx, cfg, true)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	page, err := ro.ListDead(ctx, "", 10)
	if err != nil || len(page.Items) != 2 || !page.Items[0].Unsupported || page.Items[0].Ref != "" || page.Items[1].Ref == "" {
		t.Fatal("damaged entry obstructed next row", err)
	}
	ref := page.Items[1].Ref
	raw, err := ro.ArchiveOriginal(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	digest := strings.Repeat("a", 64)
	if err = ro.RecordAgentArchive(ctx, ref, digest); err == nil {
		t.Fatal("read-only inspection mutated state")
	}
	if err = q.RecordAgentArchive(ctx, ref, digest); err != nil {
		t.Fatal(err)
	}
	second, err := OpenAgentReview(ctx, cfg, false)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	results := make(chan error, 2)
	for _, db := range []*AgentOutbox{q, second} {
		go func() { results <- db.ResolveDead(ctx, ref, digest, "retire", raw, nil) }()
	}
	if ok1, ok2 := <-results == nil, <-results == nil; ok1 == ok2 {
		t.Fatal("concurrent disposition committed zero or twice")
	}
	receipts, err := ro.ListAgentReviews(ctx, "", 10)
	if err != nil || len(receipts.Entries) != 2 || receipts.Entries[1].Action != "retire" {
		t.Fatal("missing disposition", err)
	}
}

func TestAgentDeadDelayedFirstRejectionNeverEarnsProof(t *testing.T) {
	q, _ := reviewQueue(t)
	ctx := t.Context()
	a := testAgentAction()
	if err := q.Put(ctx, a); err != nil {
		t.Fatal(err)
	}
	first, err := q.BeginDispatch(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = q.BeginDispatch(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err = q.RejectDispatch(ctx, first, "control_422"); err != nil {
		t.Fatal(err)
	}
	page, err := q.ListDead(ctx, "", 10)
	if err != nil || len(page.Items) != 1 || page.Items[0].Candidate {
		t.Fatal("ambiguous outcome marked eligible")
	}
}

func TestAgentDeadReviewTransactionAndHistory(t *testing.T) {
	q, cfg := reviewQueue(t)
	a := testAgentAction()
	a.Purpose = "private-fixture"
	rejectForTest(t, q, a, "control_422", false)
	m, err := OpenAgentReview(t.Context(), cfg, false)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	ctx := t.Context()
	page, err := m.ListDead(ctx, "", 1)
	if err != nil || len(page.Items) != 1 || !page.Items[0].Candidate {
		t.Fatal("eligible row missing", err)
	}
	ref := page.Items[0].Ref
	raw, err := m.ArchiveOriginal(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	digest := strings.Repeat("a", 64)
	if err = m.RecordAgentArchive(ctx, ref, digest); err != nil {
		t.Fatal(err)
	}
	allow := func(_ context.Context, id string, seen float64) error {
		if id != a.EventID || seen != a.ObservedAt {
			t.Fatal("wrong preflight binding")
		}
		return nil
	}
	if err = m.ResolveDead(ctx, ref, digest, "requeue", raw, nil); !errors.Is(err, ErrDeadRetry) {
		t.Fatal("missing authorization")
	}
	if err = m.ResolveDead(ctx, ref, digest, "requeue", raw, func(context.Context, string, float64) error { return errors.New("denied") }); !errors.Is(err, ErrDeadRetry) {
		t.Fatal("denial ignored")
	}
	canceled, cancel := context.WithCancel(ctx)
	err = m.ResolveDead(canceled, ref, digest, "requeue", raw, func(context.Context, string, float64) error { cancel(); return nil })
	if err == nil {
		t.Fatal("interruption ignored")
	}
	for i := 0; i < cfg.SpoolLimit; i++ {
		if err = q.Put(ctx, testAgentAction()); err != nil {
			t.Fatal(err)
		}
	}
	if err = m.ResolveDead(ctx, ref, digest, "requeue", raw, allow); !errors.Is(err, ErrQueueFull) {
		t.Fatal("capacity ignored", err)
	}
	if _, err = q.DB.Exec("DELETE FROM agent_outbox"); err != nil {
		t.Fatal(err)
	}
	if _, err = q.DB.Exec(`CREATE TRIGGER interrupted BEFORE INSERT ON agent_review WHEN NEW.action='requeue' BEGIN SELECT RAISE(ABORT,'interrupted');END`); err != nil {
		t.Fatal(err)
	}
	if err = m.ResolveDead(ctx, ref, digest, "requeue", raw, allow); err == nil {
		t.Fatal("unlogged queue write")
	}
	if n, _ := m.Pending(ctx); n != 0 {
		t.Fatal("rolled-back item became deliverable")
	}
	if stored, err := m.ArchiveOriginal(ctx, ref); err != nil || !bytes.Equal(raw, stored) {
		t.Fatal("record changed on failure")
	}
	if _, err = q.DB.Exec("DROP TRIGGER interrupted"); err != nil {
		t.Fatal(err)
	}
	if err = m.ResolveDead(ctx, ref, digest, "requeue", raw, allow); err != nil {
		t.Fatal(err)
	}
	if err = m.ResolveDead(ctx, ref, digest, "requeue", raw, allow); err == nil {
		t.Fatal("duplicate resolution")
	}
	items, err := q.DeliveryBatch(ctx)
	if err != nil || len(items) != 1 || items[0] != a {
		t.Fatal("original ID or payload not preserved", err)
	}
	d, err := q.BeginDispatch(ctx, a)
	if err != nil || d.first {
		t.Fatal("manual retry reset dispatch proof")
	}
	if err = q.RejectDispatch(ctx, d, "control_422"); err != nil {
		t.Fatal(err)
	}
	page, err = m.ListDead(ctx, "", 1)
	if err != nil || len(page.Items) != 1 || page.Items[0].Candidate || page.Items[0].Ref == ref {
		t.Fatal("second retry eligible")
	}
	history, err := m.ListAgentReviews(ctx, "", 1)
	if err != nil || len(history.Entries) != 1 || history.Entries[0].Action != "archive" || history.Next == "" {
		t.Fatal("missing archive receipt")
	}
	if _, err = m.ListDead(ctx, history.Next, 1); err == nil {
		t.Fatal("cross-lane cursor")
	}
	next, err := m.ListAgentReviews(ctx, history.Next, 2)
	if err != nil || len(next.Entries) != 2 || next.Entries[0].Action != "requeue" || next.Entries[1].Action != "rejected" || next.Next != "" {
		t.Fatal("missing disposition receipt")
	}
	if _, err = q.DB.Exec("UPDATE agent_review SET action='private-fixture' WHERE seq=1"); err != nil {
		t.Fatal(err)
	}
	if _, err = m.ListAgentReviews(ctx, "", 10); err == nil {
		t.Fatal("unsigned audit content leaked")
	}
}

func TestAgentDeadReviewNeverRevivesIneligible(t *testing.T) {
	for _, which := range []string{"control_400", "control_409", "old", "stale_identity", "uncertain", "damaged", "conflict", "expired"} {
		t.Run(which, func(t *testing.T) {
			ctx := t.Context()
			q, cfg := reviewQueue(t)
			a := testAgentAction()
			reason := "control_422"
			if strings.HasPrefix(which, "control_") {
				reason = which
			}
			if which == "old" {
				if q.Put(ctx, a) != nil || q.Reject(ctx, a, reason) != nil {
					t.Fatal("legacy row")
				}
			} else {
				rejectForTest(t, q, a, reason, which == "uncertain")
			}
			var err error
			switch which {
			case "stale_identity":
				cfg.SensorToken = strings.Repeat("z", 40)
				q.BindAgent(cfg)
			case "damaged":
				_, err = q.DB.Exec("UPDATE agent_deadletter SET payload=?", []byte{0xff, '{', 0})
			case "conflict":
				_, err = q.DB.Exec("INSERT INTO agent_outbox VALUES(?,?,?)", a.EventID, "different-fixture", model.Epoch(time.Now()))
			case "expired":
				_, err = q.DB.Exec("UPDATE agent_deadletter SET failed=created-3600")
			}
			if err != nil {
				t.Fatal(err)
			}
			page, err := q.ListDead(ctx, "", 20)
			if err != nil || len(page.Items) != 1 || page.Items[0].Candidate {
				t.Fatal("ineligible row authorized", err)
			}
			ref := page.Items[0].Ref
			raw, err := q.ArchiveOriginal(ctx, ref)
			if err != nil {
				t.Fatal(err)
			}
			digest := strings.Repeat("a", 64)
			if q.RecordAgentArchive(ctx, ref, digest) != nil {
				t.Fatal("archive receipt failed")
			}
			err = q.ResolveDead(ctx, ref, digest, "requeue", raw, func(context.Context, string, float64) error { t.Fatal("ineligible row disclosed"); return nil })
			if !errors.Is(err, ErrDeadRetry) {
				t.Fatal(err)
			}
			if err = q.ResolveDead(ctx, ref, digest, "retire", raw, nil); err != nil {
				t.Fatal(err)
			}
			if err = q.Put(ctx, a); !errors.Is(err, ErrAgentEventConflict) {
				t.Fatal("duplicate ingestion revived retired ID", err)
			}
			if which == "conflict" {
				batch, err := q.DeliveryBatch(ctx)
				if err != nil || len(batch) != 0 {
					t.Fatal("conflict sent")
				}
			}
		})
	}
}
