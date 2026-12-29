package federation

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/privatefile"
)

var offlineTestKey = [32]byte{1, 2, 3}

func drillGrant() OfflineGrant {
	start := at("2026-01-01T00:00:00Z")
	return OfflineGrant{Home: enterprise.Binding{Tenant: "synthetic", Region: "east", Site: "site-a", Residency: "east"},
		Authority: "site-writer", Epoch: 3, Lease: start.Add(72 * time.Hour), Revision: 4, Baseline: strings.Repeat("a", 64), Approval: "simulated",
		Confirmed: start, Until: start.Add(48 * time.Hour), OfflineSeconds: 30 * 3600, SettleSeconds: 30, MinimumFree: 1, Capacity: 2, Alerts: true}
}

func drillDir(t testing.TB) string {
	t.Helper()
	// TempDir owns cleanup, but its numbered subdirectory can be mode 0755.
	dir, err := privatefile.MkdirTemp(t.TempDir(), "sahara-drill-")
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func openDrill(t testing.TB, dir string, g OfflineGrant, create bool) *OfflineJournal {
	t.Helper()
	j, err := OpenOffline(t.Context(), dir, offlineTestKey, g, create)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { j.Close() })
	return j
}

func replayStep(n int64, link string) OfflineStep {
	return OfflineStep{Index: n, At: drillGrant().Confirmed.Add(time.Duration(n) * time.Second), Link: link, Clock: "trusted", Free: 1 << 30}
}

func gateStep(n int64) OfflineStep {
	s, g := replayStep(n, "online"), drillGrant()
	s.Gate = &OfflineGate{Home: g.Home, Authority: g.Authority, Epoch: g.Epoch, Revision: g.Revision, Baseline: g.Baseline, Revocations: "clear"}
	return s
}

func readStep(t *testing.T, j *OfflineJournal, in OfflineStep, phase, reason string) OfflineResult {
	t.Helper()
	got, err := j.Advance(t.Context(), in)
	if err != nil || got.Phase != phase || got.Reason != reason || got.Revision != drillGrant().Revision || phase == "paused" && (got.Alerts || got.Next != nil) {
		t.Fatal(in.Index, got, err)
	}
	return got
}

func TestOfflineReplayRecovery(t *testing.T) {
	dir := drillDir(t)
	g := drillGrant()
	j := openDrill(t, dir, g, true)
	before := replayStep(1, "hq_lost")
	before.Enqueue = &OfflineItem{Sequence: 1, Kind: "summary", Digest: strings.Repeat("b", 64)}
	if got := readStep(t, j, before, "autonomous", ""); !got.Alerts || got.Pending != 1 {
		t.Fatal(got)
	}
	if got := readStep(t, j, before, "duplicate", ""); got.Pending != 1 || got.Alerts {
		t.Fatal(got)
	}
	conflicting := before
	conflicting.Link = "region_lost"
	if _, err := j.Advance(t.Context(), conflicting); !errors.Is(err, ErrOffline) {
		t.Fatal("step collision", err)
	}
	next := replayStep(2, "region_lost")
	next.Enqueue = &OfflineItem{Sequence: 2, Kind: "receipt", Digest: strings.Repeat("c", 64)}
	if got := readStep(t, j, next, "autonomous", ""); got.Pending != 2 || !got.Alerts {
		t.Fatal(got)
	}
	full := replayStep(3, "hq_lost")
	full.Enqueue = &OfflineItem{Sequence: 3, Kind: "receipt", Digest: strings.Repeat("c", 64)}
	if got := readStep(t, j, full, "paused", "queue_full"); got.Pending != 2 || got.Cursor != 0 {
		t.Fatal(got)
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	j = openDrill(t, dir, g, false)
	shortcut := replayStep(4, "online")
	shortcut.Ack = before.Enqueue
	readStep(t, j, shortcut, "paused", "validation_required")
	old := gateStep(5)
	old.Gate.Revision--
	readStep(t, j, old, "paused", "version_mismatch")
	readStep(t, j, replayStep(6, "region_lost"), "paused", "validation_required")
	if got := readStep(t, j, gateStep(7), "reconciled", ""); got.Next == nil || *got.Next != *before.Enqueue {
		t.Fatal(got)
	}
	skip := replayStep(8, "online")
	skip.Ack = next.Enqueue
	if got := readStep(t, j, skip, "paused", "ack_mismatch"); got.Pending != 2 || got.Cursor != 0 {
		t.Fatal(got)
	}
	readStep(t, j, gateStep(9), "reconciled", "")
	first := replayStep(10, "online")
	first.Ack = before.Enqueue
	if got := readStep(t, j, first, "replay_pending", ""); got.Cursor != 1 || got.Pending != 1 || got.Next == nil || *got.Next != *next.Enqueue {
		t.Fatal(got)
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	j = openDrill(t, dir, g, false)
	if got := readStep(t, j, gateStep(11), "reconciled", ""); got.Cursor != 1 || got.Pending != 1 {
		t.Fatal(got)
	}
	duplicate := replayStep(12, "online")
	duplicate.Ack = before.Enqueue
	if got := readStep(t, j, duplicate, "duplicate_ack", ""); got.Cursor != 1 || got.Pending != 1 {
		t.Fatal(got)
	}
	second := replayStep(13, "online")
	second.Ack = next.Enqueue
	if got := readStep(t, j, second, "settling", ""); got.Cursor != 2 || got.Pending != 0 {
		t.Fatal(got)
	}
	tick := replayStep(14, "online")
	tick.At = second.At.Add(29 * time.Second)
	readStep(t, j, tick, "settling", "")
	tick.Index++
	tick.At = tick.At.Add(time.Second)
	readStep(t, j, tick, "review_only", "")
}

func TestOfflineTimeAndRevocation(t *testing.T) {
	g := drillGrant()
	for _, c := range []struct {
		name, reason string
		change       func(*OfflineStep, *OfflineGrant)
	}{
		{"expiry", "authorization_expired", func(s *OfflineStep, g *OfflineGrant) { s.At = g.Until }},
		{"lease", "authorization_expired", func(s *OfflineStep, g *OfflineGrant) { s.At = g.Confirmed.Add(time.Hour); g.Lease = s.At }},
		{"budget", "offline_limit", func(s *OfflineStep, g *OfflineGrant) { s.At = g.Confirmed.Add(30 * time.Hour) }},
		{"clock", "clock_untrusted", func(s *OfflineStep, g *OfflineGrant) { s.Clock = "unavailable" }},
		{"rollback", "clock_untrusted", func(s *OfflineStep, g *OfflineGrant) { s.At = g.Confirmed.Add(-time.Second) }},
		{"capacity", "disk_low", func(s *OfflineStep, g *OfflineGrant) { s.Free = 0 }},
		{"epoch", "authority_unverified", func(s *OfflineStep, g *OfflineGrant) { *s = gateStep(1); s.Gate.Epoch++ }},
		{"wrong tenant", "authority_unverified", func(s *OfflineStep, g *OfflineGrant) {
			*s = gateStep(1)
			s.Gate.Home.Tenant = "other"
			s.Gate.Revocations = "revoked"
		}},
		{"unchecked", "authority_unverified", func(s *OfflineStep, g *OfflineGrant) { *s = gateStep(1); s.Gate.Revocations = "" }},
		{"different plan", "version_mismatch", func(s *OfflineStep, g *OfflineGrant) { *s = gateStep(1); s.Gate.Baseline = strings.Repeat("b", 64) }},
		{"gate shortcut", "reconcile_first", func(s *OfflineStep, g *OfflineGrant) {
			*s = gateStep(1)
			s.Ack = &OfflineItem{Sequence: 1, Kind: "summary", Digest: g.Baseline}
		}},
		{"revoke priority", "revoked", func(s *OfflineStep, g *OfflineGrant) {
			*s = gateStep(1)
			s.Gate.Revision--
			s.Gate.Revocations = "revoked"
			s.At = g.Until
			s.Clock = "unavailable"
			s.Free = 0
		}},
		{"emergency", "revoked", func(s *OfflineStep, g *OfflineGrant) { s.Revoke = true }},
	} {
		t.Run(c.name, func(t *testing.T) {
			v := g
			step := replayStep(1, "hq_lost")
			c.change(&step, &v)
			dir := drillDir(t)
			j := openDrill(t, dir, v, true)
			readStep(t, j, step, "paused", c.reason)
			if c.reason == "revoked" {
				if err := j.Close(); err != nil {
					t.Fatal(err)
				}
				j = openDrill(t, dir, v, false)
				readStep(t, j, gateStep(2), "paused", "revoked")
			}
		})
	}
}

func TestOfflineConservativeCache(t *testing.T) {
	g := drillGrant()
	j := openDrill(t, drillDir(t), g, true)
	s := replayStep(1, "center_lost")
	s.CacheAt = g.Confirmed
	s.Cache = &model.PolicyReceipt{State: "cached", Policy: model.Policy{Version: 1, Mode: "observe"}}
	s.At = g.Confirmed.Add(5 * time.Minute)
	if got := readStep(t, j, s, "paused", "node_control_lost"); got.CacheMode != "observe" {
		t.Fatal(got)
	}
	s.Index++
	s.At = s.At.Add(time.Second)
	if got := readStep(t, j, s, "paused", "node_control_lost"); got.CacheMode != "paused" {
		t.Fatal(got)
	}
	s.Index++
	s.CacheAt = s.At
	s.Cache.Policy.ChallengeEnabled = true
	if got := readStep(t, j, s, "paused", "node_control_lost"); got.CacheMode != "paused" {
		t.Fatal(got)
	}
	s.Index++
	s.Cache.Policy.ChallengeEnabled = false
	expires := model.Epoch(s.At)
	s.Cache.Policy.ExpiresAt = &expires
	if got := readStep(t, j, s, "paused", "node_control_lost"); got.CacheMode != "paused" {
		t.Fatal(got)
	}
}

func TestOfflineJournalIntegrity(t *testing.T) {
	dir := drillDir(t)
	g := drillGrant()
	if _, err := OpenOffline(t.Context(), dir, offlineTestKey, g, false); err == nil {
		t.Fatal("missing checkpoint recreated")
	}
	j := openDrill(t, dir, g, true)
	if _, err := OpenOffline(t.Context(), dir, offlineTestKey, g, true); err == nil {
		t.Fatal("replaced journal")
	}
	other := g
	other.Home.Site = "other"
	if _, err := OpenOffline(t.Context(), dir, offlineTestKey, other, false); err == nil {
		t.Fatal("cross-site restore")
	}
	if _, err := OpenOffline(t.Context(), dir, [32]byte{7}, g, false); err == nil {
		t.Fatal("wrong key")
	}
	if _, err := j.db.Exec("CREATE TRIGGER fail_write BEFORE UPDATE ON offline_checkpoint BEGIN SELECT RAISE(ABORT,'disk unavailable'); END"); err != nil {
		t.Fatal(err)
	}
	step := replayStep(1, "hq_lost")
	if got, err := j.Advance(t.Context(), step); err == nil || got.Alerts || got.Phase != "" {
		t.Fatal("failed transaction returned progress", got, err)
	}
	if _, err := j.db.Exec("DROP TRIGGER fail_write"); err != nil {
		t.Fatal(err)
	}
	readStep(t, j, step, "autonomous", "")
	if _, err := j.db.Exec("UPDATE offline_checkpoint SET mac=zeroblob(32)"); err != nil {
		t.Fatal(err)
	}
	if _, err := j.Advance(t.Context(), replayStep(2, "hq_lost")); !errors.Is(err, ErrOffline) {
		t.Fatal(err)
	}
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenOffline(t.Context(), dir, offlineTestKey, g, false); !errors.Is(err, ErrOffline) {
		t.Fatal(err)
	}
}

func TestOfflineInterruptedWrite(t *testing.T) {
	// A separate test process exits inside an uncommitted transaction. Its
	// database lives only in the parent's newly created private test folder.
	const env = "SAHARA_OFFLINE_DRILL_TEST_DIR"
	g := drillGrant()
	if dir := os.Getenv(env); dir != "" {
		if !strings.HasPrefix(filepath.Base(dir), "sahara-drill-") {
			t.Fatal("invalid child directory")
		}
		db := openDrill(t, dir, g, false)
		tx, err := db.db.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		s, err := db.read(t.Context(), tx)
		if err != nil || s.LastAck.Sequence != 1 || len(s.Pending) != 1 {
			t.Fatal("child saw wrong checkpoint", err)
		}
		s.LastAck = s.Pending[0]
		s.Pending = nil
		if err = db.save(t.Context(), tx, s); err != nil {
			t.Fatal(err)
		}
		os.Exit(77)
	}
	dir := drillDir(t)
	db := openDrill(t, dir, g, true)
	a, b := replayStep(1, "hq_lost"), replayStep(2, "hq_lost")
	a.Enqueue = &OfflineItem{Sequence: 1, Kind: "summary", Digest: strings.Repeat("b", 64)}
	b.Enqueue = &OfflineItem{Sequence: 2, Kind: "receipt", Digest: strings.Repeat("c", 64)}
	readStep(t, db, a, "autonomous", "")
	readStep(t, db, b, "autonomous", "")
	readStep(t, db, gateStep(3), "reconciled", "")
	ack := replayStep(4, "online")
	ack.Ack = a.Enqueue
	readStep(t, db, ack, "replay_pending", "")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestOfflineInterruptedWrite$")
	cmd.Env = append(os.Environ(), env+"="+dir)
	output, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 77 {
		t.Fatalf("child failed before interruption: %s %v", output, err)
	}
	db = openDrill(t, dir, g, false)
	got := readStep(t, db, gateStep(5), "reconciled", "")
	if got.Cursor != 1 || got.Pending != 1 || got.Next == nil || *got.Next != *b.Enqueue {
		t.Fatal(got)
	}
	final := replayStep(6, "online")
	final.Ack = b.Enqueue
	if done := readStep(t, db, final, "settling", ""); done.Cursor != 2 || done.Pending != 0 {
		t.Fatal(done)
	}
	t.Log("uncommitted child exited; retained cursor=1 pending=1; confirmed cursor=2 pending=0")
}

func BenchmarkOfflineCheckpoint(b *testing.B) {
	db := openDrill(b, drillDir(b), drillGrant(), true)
	step := replayStep(1, "hq_lost")
	for b.Loop() {
		if got, err := db.Advance(b.Context(), step); err != nil || got.Phase != "autonomous" {
			b.Fatal(got, err)
		}
		step.Index++
	}
}
