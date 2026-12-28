package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/privatefile"
)

// This explicit local acceptance test only operates on a freshly generated
// synthetic setup site. It never uses a real site's configuration or URL.
type managedOutageReport struct {
	Scope                string    `json:"scope"`
	Platform             string    `json:"platform"`
	Binary               string    `json:"binary_sha256"`
	Started              time.Time `json:"started_utc"`
	Finished             time.Time `json:"finished_utc"`
	TargetSeconds        int       `json:"target_outage_seconds"`
	OutageMS             int64     `json:"outage_before_recovery_ms"`
	Requests             int       `json:"outage_requests"`
	Unavailable          int       `json:"unavailable_http_503"`
	PendingBeforeRestart int       `json:"pending_before_sensor_restart"`
	PendingAfterRestart  int       `json:"pending_after_sensor_restart"`
	PendingBeforeRestore int       `json:"durable_before_restore"`
	PendingAfterRestore  int       `json:"durable_after_restore"`
	Refused              int       `json:"capacity_refusals"`
	NewStream            bool      `json:"restored_export_stream_changed"`
	CommittedBefore      int       `json:"confirmed_before_fault"`
	VerifiedAfter        int       `json:"verified_evidence_after_recovery"`
	Replayed             int       `json:"verified_replayed"`
	LiveAfter            int       `json:"confirmed_after_recovery"`
	Lost                 int       `json:"missing_durable"`
	Duplicates           int       `json:"duplicate_events"`
	Mismatched           int       `json:"mismatched_evidence"`
	DrainMS              int64     `json:"restore_start_to_live_confirmation_ms"`
	AcceptanceMS         int64     `json:"restore_start_to_reconciled_ms"`
	TotalMS              int64     `json:"outage_to_reconciled_ms"`
	Passed               bool      `json:"passed"`
}

type managedOutageRig struct {
	*testing.T
	binary, root string
	site         localSite
	children     map[string]*localChild
}

func (r *managedOutageRig) start(role string) {
	r.Helper()
	if r.children[role] != nil {
		r.Fatal("attempted to restart a live owned process")
	}
	child, err := launchLocalChild(r.binary, r.root, role)
	if err != nil {
		r.Fatal("cannot launch owned test role", role)
	}
	r.children[role] = child
	select {
	case <-child.done:
		r.Fatal("owned test role exited early", role)
	case ok := <-child.bound:
		if !ok {
			r.Fatal("missing listener confirmation", role)
		}
	case <-time.After(45 * time.Second):
		r.Fatal("binding timed out", role)
	}
}

func (r *managedOutageRig) stop(role string) {
	r.Helper()
	child := r.children[role]
	if child == nil {
		return
	}
	delete(r.children, role)
	_ = child.stop.Close()
	if err := child.join(); err != nil {
		r.Error("abnormal shutdown", role)
	}
}

func (r *managedOutageRig) close() {
	for _, role := range []string{"terminal", "sensor", "control"} {
		r.stop(role)
	}
}

func (r *managedOutageRig) wait(role, state string, pending int) {
	r.Helper()
	cfg, err := r.site.roleConfig(r.root, "sensor")
	if err != nil {
		r.Fatal("invalid isolated test profile")
	}
	child := r.children[role]
	ctx, cancel := context.WithTimeout(r.Context(), 75*time.Second)
	defer cancel()
	for {
		s := siteStatusFor(ctx, r.root, r.site, cfg, role, child.started)
		if s.Owned && s.State == state && (pending < 0 || s.Pending != nil && *s.Pending == pending) {
			return
		}
		select {
		case <-child.done:
			r.Fatal("unexpected test process exit", role)
		case <-ctx.Done():
			r.Fatalf("%s did not reach %s, last state %s", role, state, s.State)
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (r *managedOutageRig) online() {
	for _, role := range []string{"control", "sensor", "terminal"} {
		r.start(role)
		r.wait(role, "ready", -1)
	}
	if code, err := selfTestBusiness(r.Context(), r.root, r.site); err != nil || code != 200 {
		r.Fatal("controlled read did not succeed")
	}
}

func (r *managedOutageRig) visitOffline() {
	r.Helper()
	if r.children["control"] != nil || roleOwnership(r.root, "control") != "unmanaged_or_stopped" || roleOwnership(r.root, "sensor") != "held" {
		r.Fatal("test does not own the required outage boundary")
	}
	// RoundTrip sends exactly one plain local read. No ambient proxy, retries,
	// redirects, credential headers or caller-selected destinations.
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+r.site.address("sensor")+"/api/status", nil)
	if err != nil {
		r.Fatal("invalid isolated request")
	}
	transport := &http.Transport{DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 16384}
	defer transport.CloseIdleConnections()
	res, err := transport.RoundTrip(req)
	if err != nil {
		r.Fatal("local HTTP boundary did not return a status")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusServiceUnavailable {
		r.Fatalf("expected unavailable, got %d", res.StatusCode)
	}
}

func (r *managedOutageRig) cli(op string, args ...string) {
	r.Helper()
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, r.binary, append([]string{"site-snapshot", op}, args...)...)
	cmd.Env = []string{}
	for _, key := range []string{"SYSTEMROOT", "WINDIR", "TEMP", "TMP", "TMPDIR"} {
		if v, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+v)
		}
	}
	configureSiteCommand(cmd)
	if err := cmd.Run(); err != nil {
		r.Fatal("site-snapshot failed", op)
	}
}

// Retain only identifiers and sealed-value digests in memory. The local report
// exposes counts, build identity and timing, never a row or participant ID.
type managedOutageLedger map[string][32]byte

func (r *managedOutageRig) ledger(queue bool) (managedOutageLedger, string, int) {
	r.Helper()
	cfg, err := r.site.roleConfig(r.root, "sensor")
	if err != nil {
		r.Fatal("invalid private sensor profile")
	}
	root := r.root
	name, role := "control.db", "control"
	query := `SELECT e.id,ev.sealed FROM events e
        JOIN sessions s ON s.id=e.session_id
        JOIN requests req ON req.event_id=e.id
        JOIN event_evidence ev ON ev.event_id=e.id
        JOIN siem_offsets si ON si.kind='interaction' AND si.source_id=e.id
        WHERE e.method='GET' AND e.target='status' AND s.transport='http' AND si.sequence>0`
	if queue {
		name, role = "outbox.db", "sensor"
		query = "SELECT id,payload FROM outbox"
	}
	if roleOwnership(root, role) != "unmanaged_or_stopped" {
		r.Fatal("ledger inspected while active")
	}
	db, err := snapshotDatabase(filepath.Join(root, role, name))
	if err != nil {
		r.Fatal("cannot open stopped ledger")
	}
	defer db.Close()
	var count, refused int
	var stream string
	if queue {
		if err = db.QueryRowContext(r.Context(), "SELECT capacity_refusals FROM outbox_recovery WHERE id=1").Scan(&refused); err != nil {
			r.Fatal("cannot read queue accounting")
		}
	} else {
		if err = db.QueryRowContext(r.Context(), "SELECT uuid,(SELECT count(*) FROM events) FROM siem_stream WHERE id=1").Scan(&stream, &count); err != nil || stream == "" {
			r.Fatal("missing export stream")
		}
	}
	rows, err := db.QueryContext(r.Context(), query)
	if err != nil {
		r.Fatal("cannot read sealed ledger")
	}
	defer rows.Close()
	result := managedOutageLedger{}
	for rows.Next() {
		var id, sealed string
		if err = rows.Scan(&id, &sealed); err != nil {
			r.Fatal("invalid ledger row")
		}
		if queue {
			var obs model.Observation
			if json.Unmarshal([]byte(sealed), &obs) != nil || obs.Validate() != nil || obs.EventID.String() != id || obs.Transport != "http" || obs.Method != "GET" || obs.Target != "status" {
				r.Fatal("unexpected queued work item")
			}
			sealed = obs.Evidence
		}
		plain, err := evidence.Open(cfg.EvidenceKey, sealed)
		if err != nil || plain.SensorID != cfg.SensorID || plain.EventID.String() != id || plain.Protocol != "http" {
			r.Fatal("sealed observation could not be verified")
		}
		if _, duplicate := result[id]; duplicate {
			r.Fatal("duplicate evidence identity")
		}
		result[id] = sha256.Sum256([]byte(sealed))
	}
	if rows.Err() != nil || (!queue && count != len(result)) {
		r.Fatal("unaccounted ledger rows")
	}
	return result, stream, refused
}

func TestManagedSiteOutageAcceptance(t *testing.T) {
	_, binary, pin, dest, seconds := prepareOutageCandidate(t, "SAHARA_MANAGED_")
	report := managedOutageReport{Scope: "local_loopback_three_role_snapshot", Platform: runtime.GOOS + "/" + runtime.GOARCH,
		Binary: pin, Started: time.Now().UTC(), TargetSeconds: seconds}
	if seconds == 40 {
		report.Scope += "_rehearsal"
	}
	root, site := testLocalSite(t)
	r := &managedOutageRig{t, binary, root, site, map[string]*localChild{}}
	defer r.close()
	key := filepath.Join(siteSnapshotFolder(t), "snapshot.key")
	archive := filepath.Join(siteSnapshotFolder(t), "snapshot.tar.age")
	restored := filepath.Join(siteSnapshotFolder(t), "isolated")
	r.cli("keygen", "--key", key)
	r.online()
	r.stop("control")
	interrupted := time.Now()
	before, stream, _ := r.ledger(false)
	if len(before) != 1 {
		t.Fatal("unexpected pre-outage ledger")
	}
	report.CommittedBefore = len(before)
	var midpoint managedOutageLedger
	for i := 0; i < seconds/10; i++ {
		due := interrupted.Add(time.Duration(i*10) * time.Second)
		select {
		case <-time.After(time.Until(due)):
		case <-t.Context().Done():
			t.Fatal("canceled during outage")
		}
		if time.Since(due) > 5*time.Second {
			t.Fatal("outage schedule lag exceeded five seconds")
		}
		if i == seconds/20 {
			r.stop("sensor")
			q, _, refused := r.ledger(true)
			if refused != 0 || len(q) != i {
				t.Fatal("incorrect durable queue at midpoint")
			}
			report.PendingBeforeRestart = len(q)
			midpoint = q
			r.start("sensor")
			r.wait("sensor", "degraded", i)
			report.PendingAfterRestart = i
		}
		report.Requests++
		r.visitOffline()
		report.Unavailable++
		r.wait("sensor", "degraded", i+1)
	}
	select {
	case <-time.After(time.Until(interrupted.Add(time.Duration(seconds) * time.Second))):
	case <-t.Context().Done():
		t.Fatal("outage was interrupted")
	}
	recovery := time.Now()
	report.OutageMS = recovery.Sub(interrupted).Milliseconds()
	r.close()
	if t.Failed() {
		return
	}
	queued, _, refused := r.ledger(true)
	report.PendingBeforeRestore, report.Refused = len(queued), refused
	if len(queued) != report.Requests || refused != 0 || report.OutageMS < int64(seconds)*1000 {
		t.Fatal("outage and durable queue did not reconcile")
	}
	for id, expected := range midpoint {
		if actual, exists := queued[id]; !exists || actual != expected {
			t.Fatal("queue contents changed across sensor restart")
		}
	}
	r.cli("create", "--site", root, "--key", key, "--output", archive)
	r.cli("verify", "--input", archive, "--key", key)
	r.cli("restore", "--input", archive, "--key", key, "--restore-to", restored, "--accept-identity-rollback")
	r.root = restored
	next, _, refused := r.ledger(true)
	retained, newStream, _ := r.ledger(false)
	report.NewStream = stream != newStream
	report.PendingAfterRestore = len(next)
	if !report.NewStream || !maps.Equal(queued, next) || !maps.Equal(before, retained) || refused != 0 {
		t.Fatal("recovered evidence, queues or stream disagree")
	}
	r.online()
	report.DrainMS = time.Since(recovery).Milliseconds()
	r.close()
	if t.Failed() {
		return
	}
	after, finalStream, _ := r.ledger(false)
	remaining, _, refused := r.ledger(true)
	if len(remaining) != 0 || refused != 0 || finalStream != newStream {
		t.Fatal("final queue or export identity mismatch")
	}
	report.VerifiedAfter = len(after)
	expected := maps.Clone(before)
	for id, hash := range queued {
		if _, exists := expected[id]; exists {
			report.Duplicates++
		}
		expected[id] = hash
	}
	for id, hash := range expected {
		if actual, ok := after[id]; !ok {
			report.Lost++
		} else if actual != hash {
			report.Mismatched++
		} else if _, queuedHere := queued[id]; queuedHere {
			report.Replayed++
		}
	}
	for id := range after {
		if _, existed := expected[id]; !existed {
			report.LiveAfter++
		}
	}
	testDoctor(t, restored, true)
	report.Finished = time.Now().UTC()
	report.AcceptanceMS = time.Since(recovery).Milliseconds()
	report.TotalMS = time.Since(interrupted).Milliseconds()
	report.Passed = report.Duplicates == 0 && report.Lost == 0 && report.Mismatched == 0 && report.LiveAfter == 1 &&
		report.Replayed == report.Requests && report.VerifiedAfter == report.Requests+2 && report.AcceptanceMS <= 900000
	b, err := json.MarshalIndent(report, "", "  ")
	if err != nil || privatefile.WriteExclusive(dest, append(b, '\n')) != nil || syncUpdateDir(filepath.Dir(dest)) != nil {
		t.Fatal("cannot publish a fresh private result")
	}
	if !report.Passed {
		t.Fatal("managed site recovery failed the fixed budget or ledger criteria")
	}
	t.Logf("verified %d queued and %d confirmed observations, full recovery %dms", report.Replayed, report.CommittedBefore+report.LiveAfter, report.AcceptanceMS)
}
