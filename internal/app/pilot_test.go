package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/pilot"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sensor"
	"github.com/Coff0xc/sahara/internal/serviceaccount"
	"github.com/Coff0xc/sahara/internal/store"
)

func TestPilotManagedCollectors(t *testing.T) {
	root, _ := testLocalSite(t)
	runtimeTLSFixture(t, root)
	// Shutdown in reverse role order so the terminal can submit its last
	// heartbeat before the hub stops. t.Context closes before test cleanups.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 20*time.Second)
	t.Cleanup(cancel)
	s := pilot.Spec{Site: strings.Repeat("9", 32), Topology: "single", Nodes: 1}
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	opts := pilotOptions{site: root}
	before, err := opts.source(ctx, s, key)
	if err != nil {
		t.Fatal("prepare local profile", err)
	}
	// Bind and confirm the TLS control listener before starting either collector.
	for _, role := range localRoles {
		bound, done := make(chan struct{}), make(chan error, 1)
		run, stop := context.WithCancel(ctx)
		t.Cleanup(stop)
		go func() {
			ready := func() error { close(bound); return nil }
			done <- serveLocalRole(context.WithValue(run, siteReadyKey{}, ready), root, role)
		}()
		select {
		case <-bound:
			t.Cleanup(func() {
				stop()
				select {
				case <-done:
				case <-time.After(10 * time.Second):
					t.Error("collector did not terminate", role)
				}
			})
		case err := <-done:
			t.Fatal("local role did not bind", role, err)
		case <-ctx.Done():
			t.Fatal("local role did not start", role)
		}
	}
	v, err := opts.source(ctx, s, key)
	if err != nil || v.profile != before.profile {
		t.Fatal("profile changed on normal start", err)
	}
	for {
		o := v.probe(ctx, pilot.Plan{Spec: s}, key)
		if o.State() == "ready" {
			if o.Free == nil || len(o.Devices) != 1 || o.Devices[0].HTTP.Recovery == nil || o.Devices[0].SSH.Recovery == nil {
				t.Fatal("missing managed counter or free space reading")
			}
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("local diagnostic not ready", o.State(), o.Reason)
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func TestPilotRegisteredCollectorsWithTLSMonitor(t *testing.T) {
	root, site := testLocalSite(t)
	cfg, err := site.roleConfig(root, "control")
	if err != nil {
		t.Fatal(err)
	}
	cfg.PilotCounters = true
	hub, err := control.New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()
	dir := siteSnapshotFolder(t)
	account := serviceaccount.Registry{StateDir: cfg.StateDir, AuditKey: cfg.AuditKey}
	if _, err := account.Issue("read-synthetic", "monitor", filepath.Join(dir, "synthetic.token"), time.Hour, time.Now()); err != nil {
		t.Fatal(err)
	}
	ep := sitesFixture(t, dir, "synthetic", "", hub.Handler)
	profile := sitesConfigFile(t, dir, ep)
	targets, err := readSitesProfile(profile)
	if err != nil || len(targets) != 1 || targets[0].failure != "" {
		t.Fatal("invalid profile", err)
	}
	// Both roles negotiate counters over their normal, authenticated
	// loopback heartbeats. The monitor itself has no ingestion permission.
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	p := pilot.Plan{Version: control.Version, Schema: store.SchemaVersion, Spec: pilot.Spec{Site: strings.Repeat("2", 32), Topology: "split", Nodes: 1}}
	v, err := (pilotOptions{profile: profile, alias: ep.Alias}).source(t.Context(), p.Spec, key)
	if err != nil {
		t.Fatal("cannot bind synthetic monitor", err)
	}
	for i, role := range []string{"sensor", "terminal"} {
		c, err := site.roleConfig(root, role)
		if err != nil {
			t.Fatal(err)
		}
		c.ControlURL = "https://" + targets[0].dial
		c.ControlPinnedCA = targets[0].ca
		makeRuntime := sensor.NewHTTP
		if i == 1 {
			makeRuntime = sensor.NewTerminal
		}
		r, err := makeRuntime(t.Context(), c)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		if _, err := r.Outbox.DB.Exec("UPDATE outbox_recovery SET capacity_refusals=?", i+1); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := r.Synchronize(t.Context()); err != nil {
				t.Fatal("collector synchronization", err)
			}
		}
	}
	o := v.probe(t.Context(), p, key)
	if len(o.Devices) != 1 || o.Devices[0].HTTP.Recovery == nil || o.Devices[0].SSH.Recovery == nil ||
		o.Devices[0].HTTP.Recovery.Refused != 1 || o.Devices[0].SSH.Recovery.Refused != 2 {
		t.Fatal("no durable counters", o.Reason)
	}
	p.Schema++
	if out := v.probe(t.Context(), p, key); out.Reason != "version" {
		t.Fatal("unrecognized center schema accepted")
	}
}

func pilotRun(t *testing.T, ok bool, args ...string) []byte {
	t.Helper()
	var out, stderr bytes.Buffer
	err := Run(t.Context(), append([]string{"pilot"}, args...), &out, &stderr)
	if (err == nil) != ok || stderr.Len() != 0 {
		t.Fatal(args[0], err)
	}
	check := out.String()
	if err != nil {
		check += err.Error()
	}
	for _, secret := range []string{"offline-1", "sensitive-node-id", "test-monitor", "sa1.", "127.0.0.1", "hub.example.invalid", "BEGIN PRIVATE", t.Name()} {
		if strings.Contains(check, secret) {
			t.Fatal("private pilot field escaped", args[0])
		}
	}
	return out.Bytes()
}

func TestPilotLocalAndPinnedMonitor(t *testing.T) {
	for _, topology := range []string{"personal", "split"} {
		t.Run(topology, func(t *testing.T) {
			now := time.Now().Unix()
			if now%pilot.DaySeconds > pilot.DaySeconds-10 {
				t.Skip("midnight boundary")
			}
			dir := siteSnapshotFolder(t)
			// Both the directory and its immediate parent must be private.
			// testing.T.TempDir's numbered directory can be 0755 on Unix.
			custody := filepath.Join(siteSnapshotFolder(t), "receipts")
			if err := privatefile.Mkdir(custody); err != nil {
				t.Fatal("private custody fixture", err)
			}
			ledger := filepath.Join(dir, "sealed")
			signing := filepath.Join(dir, "observer.pilot.key")
			review := filepath.Join(dir, "reviewer.pilot.key")
			trust := filepath.Join(dir, "observer.pilot.pub")
			approve := filepath.Join(dir, "reviewer.pilot.pub")
			pilotRun(t, true, "keygen", "--signing-key", signing, "--trust", trust)
			var pin struct {
				Digest string `json:"trust_sha256"`
			}
			if json.Unmarshal(pilotRun(t, true, "keygen", "--signing-key", review, "--trust", approve), &pin) != nil {
				t.Fatal("keygen")
			}
			self, err := os.Executable()
			var check restartPolicy
			if err != nil || check.verifyProgram(t.Context(), self) != nil {
				t.Fatal("test binary digest")
			}
			spec := pilot.Spec{Site: strings.Repeat("1", 32), Format: pilot.SpecFormat, Scope: "synthetic", Topology: topology, Start: now / pilot.DaySeconds * pilot.DaySeconds,
				Step: 900, Nodes: 1, Candidate: check.programHash, Maintenance: []pilot.Maintenance{}, Configuration: pilot.Digest([]byte("synthetic")), Authorization: pilot.Digest([]byte("test only"))}
			raw, _ := json.Marshal(spec)
			specPath := filepath.Join(dir, "synthetic.pilot.json")
			if privatefile.WriteExclusive(specPath, raw) != nil {
				t.Fatal("test plan")
			}
			var hits atomic.Int32
			var source []string
			if topology == "personal" {
				root, _ := testLocalSite(t)
				source = []string{"--site", root}
			} else {
				token := "sa1.read-test-monitor." + strings.Repeat("A", 64)
				var base map[string]any
				if json.Unmarshal(sitesRawSample(t, time.Now()), &base) != nil {
					t.Fatal("fixture")
				}
				base["pilot_schema"] = store.SchemaVersion
				base["pilot_version"] = control.Version
				lane := map[string]any{"state": "fresh", "reported_at": now, "usage": map[string]any{"ordinary": map[string]int{"depth": 0}, "lifecycle": map[string]int{"depth": 0}, "admission": map[string]int64{"tracked_since_us": (now - 86400) * 1e6, "capacity_refusals": 12}}}
				base["readings"].(map[string]any)["nodes"] = map[string]any{"sensitive-node-id": map[string]any{"registration_version": 2, "ssh_lifecycle_remaining": 100, "queues": map[string]any{"http": lane, "ssh": lane}}}
				ep := sitesFixture(t, dir, "test-monitor", token, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					hits.Add(1)
					if r.URL.Path != "/api/v1/health" || r.Header.Get(sitesRoleHeader) != "monitor" || r.Header.Get("Authorization") != "Bearer "+token {
						t.Error("wrong request")
					}
					w.Header().Set(sitesRoleHeader, "monitor")
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(base)
				}))
				source = []string{"--config", sitesConfigFile(t, dir, ep), "--alias", ep.Alias}
			}
			planArgs := func(target, file string) []string {
				return append([]string{"plan", "--ledger", target, "--spec", file, "--signing-key", signing, "--review-trust", approve, "--review-sha256", pin.Digest}, source...)
			}
			if topology == "split" {
				for _, count := range []int{21, 20} {
					boundary := spec
					boundary.Nodes = count
					raw, err := json.Marshal(boundary)
					folder := siteSnapshotFolder(t)
					file := filepath.Join(folder, "boundary.pilot.json")
					target := filepath.Join(folder, "ledger")
					if err != nil || privatefile.WriteExclusive(file, raw) != nil {
						t.Fatal("boundary plan fixture")
					}
					pilotRun(t, count == 20, planArgs(target, file)...)
					if _, err := os.Stat(target); count == 21 && !os.IsNotExist(err) || count == 20 && err != nil {
						t.Fatal("unexpected ledger at node limit", count, err)
					}
				}
			}
			var planned struct {
				Digest string `json:"plan_sha256"`
			}
			if json.Unmarshal(pilotRun(t, true, planArgs(ledger, specPath)...), &planned) != nil || len(planned.Digest) != 64 {
				t.Fatal("plan")
			}
			common := []string{"--ledger", ledger, "--plan-sha256", planned.Digest, "--receipts", custody}
			sample := append(append([]string{"sample", "--signing-key", signing}, common...), source...)
			pilotRun(t, false, sample...)
			pilotRun(t, false, append([]string{"witness", "--day", "0", "--signing-key", signing}, common...)...)
			if hits.Load() != 0 {
				t.Fatal("unapproved access")
			}
			pilotRun(t, true, append([]string{"witness", "--day", "0", "--signing-key", review}, common...)...)
			pilotRun(t, false, append([]string{"witness", "--day", "1", "--signing-key", review}, common...)...)
			var result struct {
				Complete bool `json:"capacity_counters_complete"`
				Disk     bool `json:"disk_observed"`
			}
			if json.Unmarshal(pilotRun(t, true, sample...), &result) != nil || !result.Disk || result.Complete != (topology == "split") {
				t.Fatal("sample diagnostics did not distinguish missing counters")
			}
			if now/900 == time.Now().Unix()/900 {
				pilotRun(t, false, sample...)
			}
			if topology == "split" && hits.Load() != 1 {
				t.Fatal("monitor polling not bounded", hits.Load())
			}
			var report pilot.Report
			if json.Unmarshal(pilotRun(t, true, append([]string{"verify"}, common...)...), &report) != nil || report.Status != "synthetic" || report.Captured != 1 || report.Days[0].Witnessed {
				t.Fatal("invalid report")
			}
			if topology == "split" && (report.Ready != 1 || report.FreeUnknown != report.Missing || report.MissingCounters != report.Missing) {
				t.Fatal("remote readings", report.Reasons)
			}
			if topology == "personal" && (report.Ready != 0 || report.MissingCounters != report.Due) {
				t.Fatal("stopped site considered ready")
			}
			pilotRun(t, false, append([]string{"verify", "--strict"}, common...)...)
			readable := pilotRun(t, true, append([]string{"verify", "--readable"}, common...)...)
			if !bytes.Contains(readable, []byte(report.Plan)) || !bytes.Contains(readable, []byte(report.Candidate)) || !bytes.Contains(readable, []byte(report.Configuration)) {
				t.Fatal("summary detached from frozen evidence")
			}
			path := filepath.Join(ledger, "day-01.pilot.ndjson")
			body, err := os.ReadFile(path)
			if err != nil || bytes.Contains(body, []byte("sensitive-node-id")) || bytes.Contains(body, []byte("127.0.0.1")) || bytes.Contains(body, []byte("offline-1")) {
				t.Fatal("unexpected raw fields")
			}
			if err := os.WriteFile(path, body[:len(body)-1], 0600); err != nil {
				t.Fatal(err)
			}
			pilotRun(t, false, append([]string{"verify"}, common...)...)
			if topology == "split" && hits.Load() != 1 {
				t.Fatal("verify went online")
			}
		})
	}
}

func TestPilotMeasureCLI(t *testing.T) {
	observer, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	reviewer, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	dir := siteSnapshotFolder(t)
	write := func(name string, raw []byte) string {
		t.Helper()
		path := filepath.Join(dir, name+".pilot.json")
		if err := privatefile.WriteExclusive(path, raw); err != nil {
			t.Fatal(err)
		}
		return path
	}
	hash := func(s string) string { return pilot.Digest([]byte(s)) }
	const start = 2 * pilot.DaySeconds
	site := hash("site")[:32]
	p := pilot.Plan{Format: "sahara-pilot-plan-v1", Created: pilot.DaySeconds, Version: "fixture", Schema: 1, Profile: hash("test"), Observer: observer, Reviewer: reviewer,
		Spec: pilot.Spec{Format: pilot.SpecFormat, Site: site, Scope: "synthetic", Topology: "single", Nodes: 1, Start: start, Step: 900, Maintenance: []pilot.Maintenance{},
			Candidate: hash("fixture"), Configuration: hash("config"), Authorization: hash("auth"),
			Objectives: &pilot.Objectives{MinWritesPerSecond: 1, MaxRecoveryMS: 1000, MinDrills: 1, Tenants: []pilot.Tenant{
				{Site: site, Storage: hash("s1"), Authority: hash("a1")}, {Site: hash("peer")[:32], Storage: hash("s2"), Authority: hash("a2")},
			}},
		},
	}
	body, _ := json.Marshal(p)
	raw, _ := json.Marshal(struct {
		Body      pilot.Plan `json:"body"`
		Signature []byte     `json:"signature"`
	}{p, ed25519.Sign(key, body)})
	pin := pilot.Digest(raw)
	d := pilot.DailyEvidence{Plan: pin, Day: 1, LoadStart: start, LoadEnd: start + 1, Writes: []pilot.DecisionRow{{ID: hash("write"), At: start, Result: "acknowledged"}},
		Alerts: []pilot.DecisionRow{}, Handoff: pilot.DecisionRow{ID: hash("handoff"), At: start, Result: "confirmed"}, Labor: []pilot.LaborRow{}, Boundaries: []pilot.BoundaryRow{}}
	records, _ := json.Marshal(d)
	args := []string{"measure", "--plan", write("plan", raw), "--plan-sha256", pin, "--records", write("records", records)}
	var m pilot.Measurements
	if json.Unmarshal(pilotRun(t, true, args...), &m) != nil || m.Evidence != pilot.Digest(records) || m.Plan != pin || m.Writes != 1 || m.Alerts == nil || *m.Alerts != 0 {
		t.Fatal(m)
	}
	args[6] = write("unexpected", append([]byte(`{"raw_user":"must not be retained",`), records[1:]...))
	pilotRun(t, false, args...)
}

func TestPilotNoUntrustedTimeOrPrivateFields(t *testing.T) {
	pilotRun(t, false, "sample", "--time", "yesterday")
	pilotRun(t, false, "plan", "--input", "not-used")
	if err := Run(t.Context(), []string{"pilot", "--help"}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	// A probe can decode queue fields and still reject its response state.
	// Such data must not make the durable capacity counter appear complete.
	zero := 0
	var stats pilotQueueStats
	if json.Unmarshal([]byte(`{"recovery":{"tracked_since":1,"capacity_refusals":4}}`), &stats) != nil {
		t.Fatal("synthetic queue fixture")
	}
	for _, state := range []string{"unknown", "stale"} {
		q := pilotLocalQueue(siteRoleStatus{State: state, Pending: &zero, queue: &stats})
		if q.Pending != nil || q.Recovery != nil || q.State != "unknown" {
			t.Fatal("unverified queue counted as durable")
		}
	}
	if q := pilotLocalQueue(siteRoleStatus{State: "ready", Pending: &zero, queue: &stats}); q.Recovery == nil || q.Recovery.Refused != 4 {
		t.Fatal("verified queue counter lost")
	}
	// The file's length can stay the same while its contents change.
	// A signed previous head must never be appended to a different day.
	ledger := filepath.Join(siteSnapshotFolder(t), "ledger")
	custody := filepath.Join(siteSnapshotFolder(t), "custody")
	if privatefile.Mkdir(ledger) != nil || privatefile.Mkdir(custody) != nil {
		t.Fatal("cannot create private ledger fixture")
	}
	opts := pilotOptions{op: "verify", ledger: ledger, receipts: custody}
	if err := opts.paths(); err != nil || !opts.stable(t.Context()) {
		t.Fatal("cannot pin synthetic ledger", err)
	}
	path := opts.dayFile(1)
	old, altered := []byte("one\n"), []byte("two\n")
	if appendPilot(t.Context(), path, nil, old) != nil || os.WriteFile(path, altered, 0600) != nil {
		t.Fatal("cannot prepare synthetic day change")
	}
	if err := appendPilot(t.Context(), path, old, []byte("next\n")); !errors.Is(err, errPilotPath) || !bytes.Equal(updateRead(t, path), altered) {
		t.Fatal("same-size changed day accepted", err)
	}
	if err := privatefile.WriteExclusive(opts.dayFile(2), []byte("later\n")); err != nil || !opts.laterDay(1) || opts.laterDay(2) {
		t.Fatal("later day not distinguished from current slot")
	}
	if err := os.Rename(ledger, ledger+"-prior"); err != nil || privatefile.Mkdir(ledger) != nil || opts.stable(t.Context()) {
		t.Fatal("changed ledger directory accepted")
	}
	// A split profile is re-read after the single health request. An explicit
	// monitor version declaration must also agree with the pilot body.
	dir := siteSnapshotFolder(t)
	var mode, hits atomic.Int32
	var profile string
	var changedProfile []byte
	var base map[string]any
	now := time.Now().Unix()
	if json.Unmarshal(sitesRawSample(t, time.Now()), &base) != nil {
		t.Fatal("synthetic monitor fixture")
	}
	base["pilot_version"], base["pilot_schema"] = control.Version, store.SchemaVersion
	lane := map[string]any{"state": "fresh", "reported_at": now, "usage": map[string]any{
		"ordinary": map[string]int{"depth": 0}, "lifecycle": map[string]int{"depth": 0},
		"admission": map[string]int64{"tracked_since_us": (now - 100) * 1e6, "capacity_refusals": 0},
	}}
	base["readings"].(map[string]any)["nodes"] = map[string]any{"synthetic-node": map[string]any{"registration_version": 1, "ssh_lifecycle_remaining": 100, "queues": map[string]any{"http": lane, "ssh": lane}}}
	ep := sitesFixture(t, dir, "vcheck", "sa1.read-vcheck."+strings.Repeat("A", 64), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set(sitesRoleHeader, "monitor")
		w.Header().Set("Content-Type", "application/json")
		switch mode.Load() {
		case 1:
			w.Header().Set("X-Sahara-Control-Version", "unrelated")
		case 2:
			// Change a local fixture profile while the probe is in flight.
			if os.WriteFile(profile, changedProfile, 0600) != nil {
				t.Error("cannot change synthetic profile")
			}
		}
		_ = json.NewEncoder(w).Encode(base)
	}))
	profile = sitesConfigFile(t, dir, ep)
	changed := ep
	changed.Timeout++
	changedProfile, err := json.Marshal(sitesProfile{Format: sitesFormat, Sites: []siteEndpoint{changed}})
	if err != nil {
		t.Fatal(err)
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p := pilot.Plan{Version: control.Version, Schema: store.SchemaVersion, Spec: pilot.Spec{Site: strings.Repeat("a", 32), Topology: "split", Nodes: 1}}
	remote, err := (pilotOptions{profile: profile, alias: ep.Alias}).source(t.Context(), p.Spec, key)
	if err != nil {
		t.Fatal(err)
	}
	mode.Store(1)
	if observed := remote.probe(t.Context(), p, key); observed.Reason != "version" || observed.State() != "unknown" {
		t.Fatal("contradictory version declaration accepted")
	}
	mode.Store(2)
	if observed := remote.probe(t.Context(), p, key); observed.Reason != "configuration" || observed.State() != "unknown" || len(observed.Devices) != 0 || hits.Load() != 2 {
		t.Fatal("changed monitor profile combined with earlier response")
	}
}
