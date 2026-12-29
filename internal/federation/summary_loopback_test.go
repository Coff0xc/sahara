package federation

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/analytics"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
)

// Test-only HTTPS carries the same closed JSON files the product reads.
// The sender never supplies the receiver's tenant, trust file or roster.
// The receiver reopens its independently retained batches on each review.
func TestCrossSiteSummaryLoopbackRecovery(t *testing.T) {
	f := summaryFixture(t)
	aDir, bDir := drillDir(t), drillDir(t)
	a, b := f.entries[0], f.entries[1]
	window := f.window
	window.Sites = window.Sites[:2]
	trust := maps.Clone(f.trust)
	delete(trust, f.entries[2].Summary.Stream)
	save := func(dir, name string, value any) {
		t.Helper()
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := privatefile.WriteExclusive(filepath.Join(dir, name), data); err != nil {
			t.Fatal(err)
		}
	}
	save(bDir, "window.json", window)
	save(bDir, "trust.json", trust)
	save(bDir, "local.json", []SignedSummary{b})
	save(aDir, "first.json", []SignedSummary{a})
	review := func(now time.Time, pins string, files ...string) (SummaryReview, error) {
		t.Helper()
		w, err := ReadSummaryWindow(filepath.Join(bDir, "window.json"))
		if err != nil || w.Tenant != "tenant-a" {
			t.Fatal("receiver roster", err)
		}
		p, err := analytics.ReadTrust(filepath.Join(bDir, pins))
		if err != nil {
			t.Fatal(err)
		}
		var batch []SignedSummary
		for _, name := range files {
			src, err := storage.OpenPrivate(filepath.Join(bDir, name))
			if err != nil {
				t.Fatal(err)
			}
			items, err := ReadSignedSummaries(src)
			src.Close()
			if err != nil {
				t.Fatal(err)
			}
			batch = append(batch, items...)
		}
		return ReviewSummaries(w, batch, p, now)
	}

	// Only the two named private fixture files are transferable. Closing the
	// listener also closes every pooled connection. Reopening creates a fresh
	// test certificate and port. No live site or system clock is changed.
	serve := func() *httptest.Server {
		t.Helper()
		s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || (r.URL.Path != "/first.json" && r.URL.Path != "/second.json") {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			file, err := storage.OpenPrivate(filepath.Join(aDir, r.URL.Path[1:]))
			if err != nil {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			defer file.Close()
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.Copy(w, file)
		}))
		t.Cleanup(s.Close)
		if !s.Listener.Addr().(*net.TCPAddr).IP.IsLoopback() {
			t.Fatal("non-local test listener")
		}
		s.Client().Timeout = 3 * time.Second
		s.Client().CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		return s
	}
	fetch := func(s *httptest.Server, name string) []SignedSummary {
		t.Helper()
		resp, err := s.Client().Get(s.URL + "/" + name)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK || resp.TLS == nil || len(resp.TLS.VerifiedChains) == 0 {
			t.Fatal("summary transfer failed")
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20+1))
		if err != nil || len(raw) > 1<<20 {
			t.Fatal("oversize or interrupted summary")
		}
		var wire []map[string]json.RawMessage
		if json.Unmarshal(raw, &wire) != nil || len(wire) != 1 {
			t.Fatal("wrong envelope count")
		}
		for _, e := range wire {
			var body map[string]json.RawMessage
			if len(e) != 3 || e["signature"] == nil || e["sha256"] == nil || json.Unmarshal(e["summary"], &body) != nil {
				t.Fatal("unexpected envelope")
			}
			for key := range body {
				switch key {
				case "tenant_id", "region_id", "site_id", "owner_region", "site_stream", "from", "until", "generated_at", "heartbeat_at", "revision", "previous_sha256", "actual_revision", "target_revision", "registered_nodes", "healthy_nodes", "requests", "rejected", "queue_age_seconds":
				default:
					t.Fatalf("unapproved summary field %q", key)
				}
			}
		}
		items, err := ReadSignedSummaries(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		return items
	}

	server := serve()
	save(bDir, "received.json", fetch(server, "first.json"))
	r, err := review(f.now, "trust.json", "received.json", "local.json")
	if err != nil || len(r.Sites) != 2 || r.Sites[0].Status != "current" || r.Sites[1].Status != "current" {
		t.Fatal("initial window", r, err)
	}
	server.Close()
	if resp, err := server.Client().Get(server.URL + "/first.json"); err == nil {
		resp.Body.Close()
		t.Fatal("request unexpectedly crossed disconnected transport")
	}
	expiry := a.Summary.Heartbeat.Add(120 * time.Second)
	r, err = review(expiry, "trust.json", "received.json", "local.json")
	if err != nil || len(r.Sites) != 2 || r.Sites[0].Status != "stale" || r.Sites[0].Data != nil {
		t.Fatal("stale data exposed", r, err)
	}

	change := a.Summary
	change.Revision, change.Previous, change.Healthy = 2, a.Digest, 6
	change.Generated, change.Heartbeat = expiry.Add(time.Second), expiry
	second, err := change.Sign(f.keys[0])
	if err != nil {
		t.Fatal(err)
	}
	save(aDir, "second.json", []SignedSummary{second})
	g := drillGrant()
	g.Home, g.Confirmed, g.Until, g.Lease = a.Summary.Binding, f.now, f.now.Add(time.Hour), f.now.Add(2*time.Hour)
	j := openDrill(t, aDir, g, true)
	step := func(i int64, link string) OfflineStep {
		s := replayStep(i, link)
		s.At = expiry.Add(time.Duration(i) * time.Second)
		return s
	}
	queue := step(1, "region_lost")
	queue.Enqueue = &OfflineItem{Sequence: 1, Kind: "summary", Digest: second.Digest}
	if out := readStep(t, j, queue, "autonomous", ""); out.Pending != 1 || out.Next != nil {
		t.Fatal(out)
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	j = openDrill(t, aDir, g, false)
	if out := readStep(t, j, step(2, "online"), "paused", "validation_required"); out.Pending != 1 || out.Cursor != 0 {
		t.Fatal(out)
	}
	gate := gateStep(3)
	gate.At, gate.Gate.Home = step(3, "online").At, g.Home
	next := readStep(t, j, gate, "reconciled", "").Next
	if next == nil || *next != *queue.Enqueue {
		t.Fatal("lost pending revision")
	}

	server = serve()
	received := fetch(server, "second.json")
	if received[0].Digest != next.Digest {
		t.Fatal("wrong replay digest")
	}
	save(bDir, "correction.json", received)
	save(bDir, "delayed.json", fetch(server, "first.json"))
	// The receiver has retained r1 locally. Supply r2 first, then the late
	// duplicate of r1 and the retained r1. No sorting before verification.
	files := []string{"correction.json", "delayed.json", "received.json", "local.json"}
	r, err = review(gate.At, "trust.json", files...)
	if err != nil || len(r.Sites) != 2 || r.Sites[0].Status != "current" || r.Sites[0].Data == nil ||
		r.Sites[0].Data.Revision != 2 || r.Sites[0].Data.Healthy != 6 || r.Corrections != 1 || r.Duplicates != 1 ||
		r.Sites[1].Status != "stale" || r.Sites[1].Data != nil {
		t.Fatal("out-of-order replay", r, err)
	}
	ack := step(4, "online")
	ack.Ack = next
	if out := readStep(t, j, ack, "settling", ""); out.Pending != 0 || out.Cursor != 1 {
		t.Fatal(out)
	}
	dup := step(5, "online")
	dup.Ack = next
	if out := readStep(t, j, dup, "duplicate_ack", ""); out.Pending != 0 || out.Cursor != 1 {
		t.Fatal(out)
	}

	// Receiver trust and sender authorization are independent local decisions.
	delete(trust, a.Summary.Stream)
	save(bDir, "withdrawn.json", trust)
	save(bDir, "after-withdrawal.json", fetch(server, "first.json"))
	for _, set := range [][]string{files, {"after-withdrawal.json", "local.json"}} {
		if got, err := review(step(6, "online").At, "withdrawn.json", set...); !errors.Is(err, ErrSummary) || len(got.Sites) != 0 {
			t.Fatal("withdrawn signer restored", got, err)
		}
	}
	revoke := gateStep(6)
	revoke.At, revoke.Gate.Home, revoke.Gate.Revocations = step(6, "online").At, g.Home, "revoked"
	readStep(t, j, revoke, "paused", "revoked")
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	j = openDrill(t, aDir, g, false)
	readStep(t, j, gate, "paused", "revoked")
	t.Log("HTTPS loopback, stale at 120s, r2/r1/r1 retained r2, 1 duplicate, 0 pending, 0 unapproved fields; withdrawn trust rejected, writer revocation retained on reopen")
}
