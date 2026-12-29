package enterprise

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func reviewFixture(t testing.TB) (Binding, CalendarPackage) {
	t.Helper()
	b := Binding{"synth", "east", "northwind", "east"}
	p, err := CompileCalendar(b, SyntheticCalendar(b))
	if err != nil {
		t.Fatal(err)
	}
	return b, p
}

func reviewTime(minutes int) time.Time {
	return time.Date(2027, 2, 22, 14, minutes, 0, 0, time.UTC)
}

func reviewExample(t testing.TB, p CalendarPackage, kind string, minutes int) []ReviewRead {
	t.Helper()
	steps := []string{"search", "manifest", "artifact_receipt"}
	if kind == "purchase" {
		steps = []string{"portal", "summary", "approval", "inventory", "budget", "purchase_receipt"}
	}
	reads := []ReviewRead{}
	origin := ""
	for _, step := range steps {
		rule := reviewRoles[step]
		at := reviewTime(minutes)
		snapshot := at
		if rule.protocol == "ssh" {
			snapshot = at.Truncate(6 * time.Minute)
		}
		r, ok := p.At(rule.template, snapshot, snapshot)
		if !ok {
			t.Fatal("no synthetic revision", step)
		}
		id := "evt-" + step
		reads = append(reads, ReviewRead{ID: id, Template: r.Template, Object: r.ObjectID, Revision: r.Revision, Edition: r.Edition, Digest: r.SHA256,
			Step: step, Protocol: rule.protocol, Parent: origin, Outcome: "ok", Observed: at, Received: at})
		origin = id
	}
	return reads
}

func TestReviewMatrix(t *testing.T) {
	b, p := reviewFixture(t)
	run := func(t *testing.T, events []ReviewRead, minutes int) ReviewResult {
		t.Helper()
		result, err := ReviewChain(b, p, ReviewBatch{"sahara-synthetic-review-v1", p.SHA256, reviewTime(minutes), events})
		if err != nil || result.FieldAuthorized || len(result.Rows) == 0 {
			t.Fatal(err)
		}
		return result
	}
	for _, kind := range []string{"purchase", "build"} {
		for i := 1; i <= 6; i++ {
			t.Run(fmt.Sprintf("case-%s-%02d", kind, i), func(t *testing.T) {
				events := reviewExample(t, p, kind, 0)
				last := len(events) - 1
				switch i {
				case 1:
					result := run(t, events, 1)
					if result.Receipts != 1 || result.Unresolved != 0 || result.Rows[last].Root != events[0].ID {
						t.Fatal(result)
					}
					if kind == "purchase" {
						if result.Rows[4].Reserved == nil || *result.Rows[4].Reserved != 3120 || result.Rows[3].Units == nil || *result.Rows[3].Units != 48 ||
							result.Rows[0].Reserved != nil || result.Rows[3].Reserved != nil || result.Rows[2].Approval != "approved" {
							t.Fatal(result)
						}
					} else if result.Rows[1].Manifest != "manifest.json" || result.Rows[0].Manifest != "" {
						t.Fatal(result)
					}
				case 2:
					events[1].Outcome = "denied"
					got := run(t, events, 1)
					if got.Receipts != 0 || got.Rows[1].State != "denied" || got.Rows[last].State != "unconfirmed_origin" || got.Rows[last].Reserved != nil {
						t.Fatal(got)
					}
					if q, ok := p.At("purchase-review", reviewTime(0), reviewTime(0)); !ok || q.Purchase.Reserved != 3120 {
						t.Fatal("denial mutated order")
					}
				case 3:
					if kind == "purchase" {
						old := events[:4]
						old[3].Observed, old[3].Received = reviewTime(4), reviewTime(4)
						snapshot := run(t, old, 4).Rows[3]
						if snapshot.Units == nil || *snapshot.Units != 48 || !snapshot.Snapshot.Equal(reviewTime(0)) {
							t.Fatal(snapshot)
						}
						live := run(t, reviewExample(t, p, kind, 4), 4)
						if live.Rows[2].Approval != "withdrawn" || live.Rows[3].State != "revision_conflict" || live.Receipts != 0 {
							t.Fatal(live)
						}
						updated := run(t, reviewExample(t, p, kind, 6), 6)
						if updated.Rows[3].Units == nil || *updated.Rows[3].Units != 0 || updated.Rows[4].Reserved == nil || *updated.Rows[4].Reserved != 0 ||
							updated.Receipts != 0 || updated.Rows[last].State != "not_ready" {
							t.Fatal(updated)
						}
					} else {
						events[0].Received = reviewTime(2)
						slices.Reverse(events)
						prior := run(t, events, 1)
						if prior.Receipts != 0 || prior.Rows[0].State != "missing_origin" {
							t.Fatal(prior)
						}
						if got := run(t, events, 2); got.Receipts != 1 || got.Unresolved != 0 {
							t.Fatal(got)
						}
						now := run(t, events, 1)
						if digest(prior) != digest(now) {
							t.Fatal("a late arrival rewrote the previous decision")
						}
					}
				case 4:
					// Same actor, name or template is never a handoff. Even a named edge
					// cannot bridge an order or a revision boundary.
					later := reviewExample(t, p, kind, 60)
					if kind == "purchase" {
						later = reviewExample(t, p, kind, 24*60+30)
						if later[0].Edition == events[0].Edition {
							t.Fatal("need distinct order")
						}
					}
					later[0] = events[0]
					got := run(t, later, 24*60+32)
					if got.Receipts != 0 || got.Rows[1].State != "revision_conflict" {
						t.Fatal(got)
					}
					later[1].Parent = ""
					if got := run(t, later, 24*60+32); got.Rows[1].State != "missing_origin" {
						t.Fatal(got)
					}
				case 5:
					events[0].Removed = reviewTime(2)
					if got := run(t, events, 1); got.Receipts != 1 {
						t.Fatal(got)
					}
					got := run(t, events, 3)
					if got.Receipts != 0 || got.Rows[0].State != "origin_removed" || got.Rows[1].State != "missing_origin" || got.Rows[0].Object != "" {
						t.Fatal(got)
					}
				case 6:
					extra := events[last]
					extra.ID = "evt-retry"
					extra.Received = reviewTime(1)
					got := run(t, append(events, events[last], extra), 2)
					if got.Receipts != 1 || got.Replayed != 2 || got.Rows[last+1].State != "repeat_receipt" {
						t.Fatal(got)
					}
				}
			})
		}
	}
}

func TestReviewInputAndScope(t *testing.T) {
	b, p := reviewFixture(t)
	data := reviewExample(t, p, "purchase", 0)
	batch := ReviewBatch{"sahara-synthetic-review-v1", p.SHA256, reviewTime(2), data}
	raw, _ := json.Marshal(batch)
	for _, invalid := range []string{
		strings.Replace(string(raw), "event_id", "EVENT_ID", 1),
		strings.Replace(string(raw), `"result":`, `"result":"denied","result":`, 1),
		strings.Replace(string(raw), `"format":`, `"approval":true,"format":`, 1),
	} {
		var dst ReviewBatch
		if Decode(strings.NewReader(invalid), &dst) == nil {
			t.Fatal("invalid key accepted")
		}
	}
	bad := func(b Binding, p CalendarPackage, q ReviewBatch) {
		t.Helper()
		if r, err := ReviewChain(b, p, q); err == nil || len(r.Rows) != 0 {
			t.Fatal("accepted invalid input")
		}
	}
	bad(Binding{"other", b.Region, b.Site, b.Residency}, p, batch)
	altered := batch
	altered.Package = strings.Repeat("0", 64)
	bad(b, p, altered)
	altered = batch
	other := data[0]
	other.Outcome = "denied"
	altered.Events = append(slices.Clone(data), other)
	bad(b, p, altered)
	other = data[0]
	other.Protocol = "mcp"
	altered.Events = []ReviewRead{other}
	bad(b, p, altered)
	for _, r := range p.History {
		if r.Purchase != nil {
			r.Purchase.Reserved++
			break
		}
	}
	bad(b, p, batch)
}

func BenchmarkReviewChain(b *testing.B) {
	scope, p := reviewFixture(b)
	q := ReviewBatch{"sahara-synthetic-review-v1", p.SHA256, reviewTime(1), append(reviewExample(b, p, "purchase", 0), reviewExample(b, p, "build", 0)...)}
	b.ReportAllocs()
	for b.Loop() {
		if got, err := ReviewChain(scope, p, q); err != nil || got.Receipts != 2 {
			b.Fatal(err)
		}
	}
}
