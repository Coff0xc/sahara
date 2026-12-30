package analytics

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
)

func TestAnalyticsIntakeRefusals(t *testing.T) {
	for name, modify := range map[string]func(*fixture){
		"pending":             func(f *fixture) { f.exec("UPDATE pages SET pending=x'00' WHERE id=1") },
		"wrong_format":        func(f *fixture) { f.exec("UPDATE destination SET format='elastic'") },
		"wrong_version":       func(f *fixture) { f.exec("PRAGMA user_version=2") },
		"declared_large":      func(f *fixture) { f.exec("UPDATE pages SET size=8388609 WHERE id=1") },
		"gap_on_record":       func(f *fixture) { f.exec(`UPDATE pages SET gaps='[{"from":4,"through":4}]' WHERE id=2`) },
		"missing_page":        func(f *fixture) { f.exec("DELETE FROM pages WHERE id=2") },
		"missing_fingerprint": func(f *fixture) { f.exec("DELETE FROM seen WHERE event_id=?", row(1, 1, jan, "http").Event.ID) },
		"cursor_change":       func(f *fixture) { f.exec("UPDATE pages SET start=1 WHERE id=2") },
		"watermark_decrease":  func(f *fixture) { f.exec("UPDATE pages SET watermark=10 WHERE id=1") },
		"bad_hash":            func(f *fixture) { f.exec("UPDATE pages SET digest=? WHERE id=2", strings.Repeat("a", 64)) },
		"unapproved_field": func(f *fixture) {
			line := read(f.t, f.part(1))
			raw := append([]byte(`{"unapproved":"synthetic-only",`), line[1:]...)
			ok(f.t, os.WriteFile(f.part(1), raw, 0600))
			f.exec("UPDATE pages SET digest=?,size=? WHERE id=1", hash(raw), len(raw))
		},
		"truncated": func(f *fixture) { ok(f.t, os.Truncate(f.part(1), 12)) },
		"oversized_line": func(f *fixture) {
			raw := []byte(strings.Repeat("0", 65536) + "\n")
			ok(f.t, os.WriteFile(f.part(1), raw, 0600))
			f.exec("UPDATE pages SET digest=?,size=? WHERE id=1", hash(raw), len(raw))
		},
		"no_newline": func(f *fixture) {
			raw := read(f.t, f.part(1))
			raw = raw[:len(raw)-1]
			ok(f.t, os.WriteFile(f.part(1), raw, 0600))
			f.exec("UPDATE pages SET digest=?,size=? WHERE id=1", hash(raw), len(raw))
		},
		"link": func(f *fixture) {
			if err := os.Link(f.part(1), filepath.Join(f.source, "second-link")); err != nil {
				f.t.Skip("hard links not available")
			}
		},
		"journal": func(f *fixture) {
			ok(f.t, privatefile.WriteExclusive(filepath.Join(f.source, ledgerName+"-journal"), []byte("synthetic")))
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.example()
			modify(f)
			if _, err := PlanBatch(t.Context(), f.config()); err == nil || strings.Contains(err.Error(), f.source) {
				t.Fatal("unsafe or inconsistent source permitted")
			}
			files, err := os.ReadDir(f.store)
			ok(t, err)
			if len(files) != 0 {
				t.Fatal("plan wrote store")
			}
		})
	}
	t.Run("segment_changed_after_open", func(t *testing.T) {
		f := newFixture(t)
		f.example()
		path := f.part(1)
		file, err := storage.OpenPrivate(path)
		ok(t, err)
		defer file.Close()
		before, err := file.Stat()
		ok(t, err)
		if !segmentUnchanged(path, file, before) {
			t.Fatal("unchanged segment refused")
		}
		t.Run("added_link", func(t *testing.T) {
			alias := filepath.Join(f.source, "copy.ndjson")
			if err := os.Link(path, alias); err != nil {
				t.Skip("hard link unavailable on local filesystem")
			}
			defer os.Remove(alias)
			if segmentUnchanged(path, file, before) {
				t.Fatal("new hard link passed final segment check")
			}
		})
		t.Run("changed_permissions", func(t *testing.T) {
			if runtime.GOOS == "windows" {
				t.Skip("POSIX permission change case")
			}
			ok(t, os.Chmod(path, 0644))
			defer os.Chmod(path, 0600)
			if segmentUnchanged(path, file, before) {
				t.Fatal("changed permissions passed final segment check")
			}
		})
	})
}

func TestAnalyticsApprovalAndAtomicPage(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	f.append(streamA, 0, 1, 3, nil, row(1, 1, jan, "http"))
	f.append(streamA, 1, 3, 3, nil, row(2, 2, jan, "http"), row(1, 3, jan+1, "ssh"))
	// Simulate an index whose total is consistent with the ledger but whose
	// membership has drifted. The write transaction still must refuse the
	// repeated identity when it reduces the second page.
	f.exec("INSERT INTO seen VALUES(?)", row(9, 9, jan, "http").Event.ID)
	c := f.approve()
	stale := c
	stale.Through = 1
	if _, err := Ingest(ctx, stale); !errors.Is(err, ErrApproval) {
		t.Fatal("page range substitution")
	}
	other, err := privatefile.MkdirTemp(filepath.Dir(f.store), "new-")
	ok(t, err)
	stale = c
	stale.Store = other
	if _, err := Ingest(ctx, stale); !errors.Is(err, ErrApproval) {
		t.Fatal("directory substitution")
	}
	res, err := Ingest(ctx, c)
	if !errors.Is(err, ErrConflict) || res.State != "incomplete" || res.Applied != 1 {
		t.Fatalf("cross-page conflict: %+v %v", res, err)
	}
	// A record in the failing page had already entered the transaction.
	// Both its fingerprint and the partial aggregate must be absent.
	status, err := Status(ctx, f.store)
	ok(t, err)
	if status.Retained != 1 || status.Pages != 1 || len(status.Months) != 1 {
		t.Fatal("partial page was exposed")
	}
	f.exec("UPDATE destination SET origin=?", hash([]byte("synthetic-replacement")))
	if _, err := PlanBatch(ctx, f.config()); !errors.Is(err, ErrConflict) {
		t.Fatal("mixed origins")
	}
}

func TestAnalyticsRejectsSubstitutedSourceIdentityIndex(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	first := row(1, 1, jan, "http")
	second := row(2, 2, jan+1, "ssh")
	third := row(3, 3, jan+2, "http")
	f.append(streamA, 0, 1, 3, nil, first)
	f.append(streamA, 1, 3, 3, nil, second, third)
	config := f.approve()
	replacement := row(9, 9, jan, "http").Event.ID
	f.exec("UPDATE seen SET event_id=? WHERE event_id=?", replacement, third.Event.ID)
	if _, err := PlanBatch(ctx, f.config()); !errors.Is(err, ErrSource) {
		t.Fatalf("equal-size source index substitution produced an approval: %v", err)
	}
	files, err := os.ReadDir(f.store)
	ok(t, err)
	if len(files) != 0 {
		t.Fatal("a refused review created analytics state")
	}
	result, err := Ingest(ctx, config)
	if !errors.Is(err, ErrSource) || result.State != "incomplete" || result.Applied != 1 {
		t.Fatalf("substitution after review did not preserve the valid committed prefix: %+v %v", result, err)
	}
	status, err := Status(ctx, f.store)
	ok(t, err)
	if status.Pages != 1 || status.Retained != 1 || len(status.Months) != 1 || status.Months[0].Events != 1 {
		t.Fatalf("refused page changed retained data: %+v", status)
	}
	f.exec("UPDATE seen SET event_id=? WHERE event_id=?", third.Event.ID, replacement)
	result, err = Ingest(ctx, config)
	ok(t, err)
	if result.Replayed != 1 || result.Applied != 1 || result.Stored != 2 {
		t.Fatalf("restored index did not resume from the committed prefix: %+v", result)
	}
	status, err = Status(ctx, f.store)
	ok(t, err)
	if status.Pages != 2 || status.Retained != 3 {
		t.Fatalf("restored index did not reconcile: %+v", status)
	}
}

func TestAnalyticsEmptyPagesAndLimits(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	empty, err := PlanBatch(ctx, f.config())
	ok(t, err)
	if empty.State != "no_new_export_pages" || empty.Approval != "" || empty.Available != 0 {
		t.Fatal("unpublished source must not approve any import")
	}
	if entries, err := os.ReadDir(f.store); err != nil || len(entries) != 0 {
		t.Fatal("empty plan initialized a stats store")
	}
	f.append(streamA, 0, 0, 0, nil)
	f.append(streamA, 0, 7, 7, []span{{1, 7}})
	f.append(streamB, 0, 0, 0, nil)
	f.load()
	s, err := Status(ctx, f.store)
	ok(t, err)
	if s.Pages != 3 || s.Missing != 7 || s.Retained != 0 || s.StreamChanges != 1 {
		t.Fatal("empty source was misreported")
	}
	p, err := PlanBatch(ctx, f.config())
	ok(t, err)
	if p.State != "no_new_export_pages" || p.Approval != "" {
		t.Fatal("ambiguous no-op")
	}
	for _, c := range []Batch{
		{Store: f.source, Source: f.source},
		{Store: f.store, Source: f.source, From: 1, Through: 10},
		{Store: f.store, Source: f.source, From: 2, Through: 1},
		{Store: f.store, Source: f.source, From: -1},
	} {
		if _, err := PlanBatch(ctx, c); err == nil {
			t.Fatal("invalid intake range or overlapping directories")
		}
	}
	for _, q := range []Filter{
		{From: "2024-02-02", To: "2024-02-01"},
		{From: "2024-01-01", To: "2024-03-01", Bucket: "hour"},
		{From: "2024-01-01", To: "2024-03-01", Protocol: "any"},
		{From: "2024-01-01", To: "2024-03-01", Bucket: "year"},
		{From: "2024-01-01", To: "2040-01-01"},
	} {
		q.Store = f.store
		if _, err := Query(ctx, q); !errors.Is(err, ErrRange) {
			t.Fatal("invalid query")
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := PlanBatch(cancelled, f.config()); !errors.Is(err, context.Canceled) {
		t.Fatal("ignored cancellation")
	}
}

func TestAnalyticsRefusesFutureLedgerGap(t *testing.T) {
	f := newFixture(t)
	f.example()
	// Review a small prefix of an otherwise complete source. A missing future
	// page cannot be ignored just because its body was outside the batch.
	c := f.config()
	c.From, c.Through = 1, 1
	if _, err := PlanBatch(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	f.exec("DELETE FROM pages WHERE id=2")
	if _, err := PlanBatch(t.Context(), c); !errors.Is(err, ErrSource) {
		t.Fatalf("missing future page: %v", err)
	}
}

func TestAnalyticsRefusesUnreconciledStore(t *testing.T) {
	f := newFixture(t)
	f.example()
	f.load()
	f.append(streamB, 2, 3, 3, nil, row(4, 3, jan+1, "http"))
	approved := f.approve()
	d, err := store(t.Context(), f.store, true, false)
	ok(t, err)
	_, err = d.Exec("DELETE FROM seen WHERE month=202401")
	ok(t, err)
	d.close()
	if _, err := Status(t.Context(), f.store); !errors.Is(err, ErrStore) {
		t.Fatal("index drift")
	}
	if _, err := Retain(t.Context(), Retention{Store: f.store, Before: "2024-02-01"}); !errors.Is(err, ErrStore) {
		t.Fatal("unsafe retention")
	}
	if _, err := PlanBatch(t.Context(), f.config()); !errors.Is(err, ErrStore) {
		t.Fatal("approved import plan from an inconsistent target")
	}
	if _, err := Ingest(t.Context(), approved); !errors.Is(err, ErrStore) {
		t.Fatal("imported into an inconsistent target")
	}
}
