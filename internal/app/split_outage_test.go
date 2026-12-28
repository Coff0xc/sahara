package app

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/controlclient"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/google/uuid"
)

const splitPeriod = 10 * time.Second

type splitReading struct {
	Inputs          int  `json:"outage_reads"`
	LiveUnavailable int  `json:"outage_http_503"`
	Admitted        int  `json:"persisted_ids"`
	Passive         int  `json:"passive_ids"`
	Refusals        int  `json:"capacity_refusals"`
	Unknown         int  `json:"unattributed_reads"`
	Restarted       bool `json:"collector_restarted"`
	Preserved       int  `json:"pre_restart_ids_preserved"`
	Recovered       int  `json:"wal_rehearsals"`
	Peak            int  `json:"peak_observed_depth"`
	Pending         *int `json:"last_observed_depth"`
}
type splitResult struct {
	Format         string           `json:"format"`
	Program        string           `json:"binary_sha256"`
	OS             string           `json:"os"`
	Arch           string           `json:"arch"`
	Started        time.Time        `json:"started_utc"`
	Ended          time.Time        `json:"ended_utc"`
	Requested      int              `json:"outage_target_seconds"`
	Interval       int              `json:"interval_seconds"`
	Phase          string           `json:"last_phase"`
	Nodes          [2]splitReading  `json:"nodes"`
	Warm           int              `json:"confirmed_warmup"`
	New            int              `json:"confirmed_after_recovery"`
	DownChecks     int              `json:"center_offline_checks"`
	MaxLag         int64            `json:"max_schedule_lag_ms"`
	Held           int64            `json:"center_offline_ms"`
	Ready          *int64           `json:"restart_to_storage_ready_ms"`
	Replayed       *int64           `json:"restart_to_backlog_reconciled_ms"`
	RTO            *int64           `json:"restart_to_new_events_verified_ms"`
	Total          *int64           `json:"outage_to_new_events_verified_ms"`
	RPO            *int             `json:"rpo_missing_persisted_ids"`
	Duplicate      *int             `json:"duplicate_rows"`
	Unexpected     *int             `json:"unexpected_rows"`
	MissingInitial *int             `json:"missing_warmup_ids"`
	Passed         bool             `json:"passed"`
	Full           bool             `json:"full_1800s_accepted"`
	Cold           *splitColdResult `json:"cold_recovery,omitempty"`
}

type splitChild struct {
	cmd  *exec.Cmd
	done chan struct{}
}

func (p *splitChild) alive() bool {
	if p == nil {
		return false
	}
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}
func (p *splitChild) kill() bool {
	if !p.alive() || p.cmd.Process.Kill() != nil {
		return false
	}
	select {
	case <-p.done:
		return true
	case <-time.After(8 * time.Second):
		return false
	}
}

type splitDevice struct {
	node, dir, key, addr, path string
	child                      *splitChild
	ids                        map[string]bool
	stats                      *splitReading
}
type splitDrill struct {
	ctx              context.Context
	binary, work, db string
	admin            *adminFixture
	tls              *http.Client
	http             *http.Client
	center           *splitChild
	centerArgs       []string
	devices          []*splitDevice
	result           *splitResult
	cold             *splitColdScenario
}

func TestSplitSiteOutageAcceptance(t *testing.T) {
	runSplitAcceptance(t, false)
}

func TestSplitColdRecoveryAcceptance(t *testing.T) {
	runSplitAcceptance(t, true)
}

// Every topology launches only a pinned private copy. This keeps a later
// replacement of a development build from changing the mid-drill restart.
func prepareOutageCandidate(t *testing.T, prefix string) (work, binary, pin, output string, seconds int) {
	t.Helper()
	source := os.Getenv(prefix + "BINARY")
	pin = os.Getenv(prefix + "SHA256")
	duration := os.Getenv(prefix + "OUTAGE_SECONDS")
	report := os.Getenv(prefix + "REPORT")
	if source == "" && pin == "" && duration == "" && report == "" {
		t.Skip("explicit private local drill only: " + prefix + "BINARY, SHA256, OUTAGE_SECONDS and REPORT")
	}
	if !filepath.IsAbs(source) || strings.HasPrefix(filepath.FromSlash(source), "\\\\") || len(pin) != 64 ||
		(duration != "40" && duration != "1800") || !filepath.IsAbs(report) || filepath.Ext(report) != ".json" {
		t.Fatal("require explicit candidate, digest, 40 or 1800 seconds and new private JSON output")
	}
	output, err := fleetAdminPath(report, true)
	if err != nil {
		t.Fatal("unsafe report path or existing report")
	}
	seconds, _ = strconv.Atoi(duration)
	if until, ok := t.Deadline(); ok && time.Until(until) < time.Duration(seconds)*time.Second+4*time.Minute {
		t.Fatal("give the recovery drill at least four additional minutes")
	}
	work = siteSnapshotFolder(t)
	src, err := os.Lstat(source)
	if err != nil || !src.Mode().IsRegular() || src.Size() < 1 || src.Size() > 128<<20 {
		t.Fatal("invalid test program")
	}
	f, err := os.Open(source)
	if err != nil {
		t.Fatal("cannot open test program")
	}
	opened, statErr := f.Stat()
	if statErr != nil || !os.SameFile(opened, src) {
		f.Close()
		t.Fatal("unexpected candidate file")
	}
	raw, err := io.ReadAll(io.LimitReader(f, src.Size()+1))
	sum := sha256.Sum256(raw)
	if f.Close() != nil || err != nil || int64(len(raw)) != src.Size() || hex.EncodeToString(sum[:]) != pin {
		t.Fatal("candidate SHA-256 mismatch")
	}
	binary = filepath.Join(work, "sahara")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	if privatefile.WriteExclusive(binary, raw) != nil || os.Chmod(binary, 0700) != nil {
		t.Fatal("private candidate copy")
	}
	clear(raw)
	if digest, err := retentionDigest(t.Context(), binary); err != nil || digest != pin {
		t.Fatal("copied candidate identity")
	}
	return work, binary, pin, output, seconds
}

func runSplitAcceptance(t *testing.T, cold bool) {
	prefix := "SAHARA_SPLIT_"
	if cold {
		prefix = "SAHARA_SPLIT_COLD_"
	}
	work, binary, pin, output, seconds := prepareOutageCandidate(t, prefix)
	outage := time.Duration(seconds) * time.Second
	result := splitResult{Format: "sahara-split-outage-v1", Program: pin, Started: time.Now().UTC(), Requested: seconds, Interval: int(splitPeriod / time.Second), OS: runtime.GOOS, Arch: runtime.GOARCH, Phase: "prepare"}
	// Only aggregate counters and durations leave the temporary test rooms.
	defer func() {
		result.Passed = result.Phase == "complete" && !t.Failed()
		result.Full = result.Passed && result.Held >= 1800000 && seconds == 1800
		result.Ended = time.Now().UTC()
		raw, err := json.Marshal(result)
		if err != nil || privatefile.WriteExclusive(output, append(raw, '\n')) != nil || syncUpdateDir(filepath.Dir(output)) != nil {
			t.Error("cannot publish split-site report")
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), outage+3*time.Minute)
	defer cancel()
	d := &splitDrill{ctx: ctx, binary: binary, work: work, result: &result}
	if cold {
		result.Format = "sahara-split-cold-v1"
		result.Cold = &splitColdResult{}
		d.cold = &splitColdScenario{}
	}
	d.prepare(t)
	d.exercise(t, outage)
}

func (d *splitDrill) command(args ...string) *exec.Cmd {
	cmd := exec.CommandContext(d.ctx, d.binary, args...)
	cmd.Dir = d.work
	cmd.Env = []string{}
	for _, key := range []string{"SYSTEMROOT", "WINDIR", "TEMP", "TMP", "TMPDIR"} {
		if v, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+v)
		}
	}
	configureSiteCommand(cmd)
	return cmd
}
func (d *splitDrill) run(t *testing.T, args ...string) []byte {
	t.Helper()
	raw, err := d.command(args...).Output()
	if err != nil || len(raw) > 64<<10 {
		t.Fatalf("candidate command failed in %s", d.result.Phase)
	}
	return raw
}
func (d *splitDrill) launch(t *testing.T, args ...string) *splitChild {
	t.Helper()
	c := &splitChild{cmd: d.command(args...), done: make(chan struct{})}
	if err := c.cmd.Start(); err != nil {
		t.Fatalf("child launch failed in %s", d.result.Phase)
	}
	go func() { _ = c.cmd.Wait(); close(c.done) }()
	t.Cleanup(func() {
		if c.alive() {
			_ = c.kill()
		}
		select {
		case <-c.done:
		case <-time.After(8 * time.Second):
			t.Error("owned child cleanup exceeded deadline")
		}
	})
	return c
}
func (d *splitDrill) wait(t *testing.T, limit time.Duration, ok func() bool) {
	t.Helper()
	until := time.Now().Add(limit)
	for time.Now().Before(until) && d.ctx.Err() == nil {
		if ok() {
			return
		}
		time.Sleep(120 * time.Millisecond)
	}
	t.Fatalf("deadline in %s", d.result.Phase)
}
func (d *splitDrill) prepare(t *testing.T) {
	d.admin = newAdminFixture(t)
	f := d.admin
	// Reserve five distinct numeric loopback ports before provisioning.
	var held []net.Listener
	for range 5 {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal("loopback reservation")
		}
		t.Cleanup(func() { _ = l.Close() })
		held = append(held, l)
	}
	ctrl := siteSnapshotFolder(t)
	d.db = filepath.Join(ctrl, "control.db")
	f.origin = "https://" + held[0].Addr().String()
	d.centerArgs = []string{"serve", "control", "--state-dir", ctrl, "--host", "127.0.0.1", "--port", strconv.Itoa(held[0].Addr().(*net.TCPAddr).Port)}
	env := fmt.Sprintf("TRAP_CONTROL_URL=%s\nTRAP_CONTROL_TLS_CERT=%s\nTRAP_CONTROL_TLS_KEY=%s\nTRAP_ADMIN_TOKEN=%s\nTRAP_AUDIT_KEY=%s\nTRAP_SENSOR_TOKEN=%s\nTRAP_PRIVACY_KEY=%s\n", f.origin, f.certFile, f.keyFile, f.token, drillSecret(), drillSecret(), drillSecret())
	if privatefile.WriteExclusive(filepath.Join(ctrl, ".env"), []byte(env)) != nil {
		t.Fatal("cannot provision isolated TLS center")
	}
	var err error
	d.tls, err = controlclient.New(config.Config{ControlURL: f.origin, ControlPinnedCA: f.ca})
	if err != nil {
		t.Fatal("test CA")
	}
	d.tls.Timeout = 2 * time.Second
	d.tls.Transport.(*http.Transport).DisableKeepAlives = true
	d.http = &http.Client{Timeout: 9 * time.Second, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 16 << 10}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	t.Cleanup(d.tls.CloseIdleConnections)
	t.Cleanup(d.http.CloseIdleConnections)
	held[0].Close()
	d.result.Phase = "start_tls"
	d.center = d.launch(t, d.centerArgs...)
	d.wait(t, 15*time.Second, d.ready)
	d.result.Phase = "activate"
	digest := strings.TrimSpace(string(d.run(t, f.command("prepare")...)))
	if len(digest) != 64 {
		t.Fatal("batch commitment")
	}
	batch, err := f.load()
	if err != nil || len(batch.Nodes) != 2 || batch.Origin != f.origin {
		t.Fatal("invalid synthetic batch")
	}
	d.run(t, f.command("activate", "--confirm-sha256", digest)...)
	for i, item := range batch.Nodes {
		d.result.Phase = "install"
		first, second := held[1+i*2], held[2+i*2]
		dir := filepath.Join(siteSnapshotFolder(t), "device")
		v := &splitDevice{node: item.ID, dir: dir, key: filepath.Join(f.root, item.ID+".key"), addr: first.Addr().String(), path: filepath.Join(dir, "sensor", "outbox.db"), ids: map[string]bool{}, stats: &d.result.Nodes[i]}
		secondPort := second.Addr().(*net.TCPAddr).Port
		first.Close()
		second.Close()
		var check fleetDeviceReport
		raw := d.run(t, "fleet", "install", "--bundle", filepath.Join(f.dir, fleetDeliveryFile(v.node)), "--id", v.node, "--origin", f.origin, "--sha256", item.SHA256, "--key", v.key, "--node", dir, "--http-port", strings.Split(v.addr, ":")[1], "--ssh-port", strconv.Itoa(secondPort))
		if json.Unmarshal(raw, &check) != nil || check.ID != v.node || check.HTTP != v.addr || check.Online {
			t.Fatal("device receipt")
		}
		d.devices = append(d.devices, v)
		d.startCollector(t, v, true)
	}
}

func (d *splitDrill) ready() bool {
	return d.center.alive() && d.get(d.tls, d.admin.origin+"/readyz", nil) == http.StatusOK && d.center.alive()
}
func (d *splitDrill) offline(t *testing.T) {
	if d.center.alive() || d.get(d.tls, d.admin.origin+"/readyz", nil) != 0 {
		t.Fatal("center not offline")
	}
	l, err := net.Listen("tcp4", strings.TrimPrefix(d.admin.origin, "https://"))
	if err != nil {
		t.Fatal("center address unexpectedly occupied")
	}
	l.Close()
	d.result.DownChecks++
}
func (d *splitDrill) get(c *http.Client, endpoint string, dst any) int {
	req, err := http.NewRequestWithContext(d.ctx, http.MethodGet, endpoint, nil)
	if err != nil || req.URL.Hostname() != "127.0.0.1" || req.URL.RawQuery != "" {
		return 0
	}
	req.Header.Set("User-Agent", "Sahara-Local-Recovery-Check/1")
	res, err := c.Do(req)
	if err != nil {
		return 0
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 64<<10+1))
	if err != nil || len(raw) > 64<<10 {
		return 0
	}
	if res.StatusCode == http.StatusOK && dst != nil && json.Unmarshal(raw, dst) != nil {
		return 0
	}
	return res.StatusCode
}
func (v *splitDevice) owns() bool {
	if !v.child.alive() {
		return false
	}
	file, err := storage.OpenPrivate(filepath.Join(v.dir, "sensor", "role.lock"))
	if err != nil {
		return false
	}
	defer file.Close()
	if err := lockSiteFile(file, false); err != nil {
		return lockConflict(err)
	}
	unlockSiteFile(file)
	return false
}
func (d *splitDrill) health(v *splitDevice) int {
	if !v.owns() {
		return 0
	}
	var h struct {
		Ready   bool   `json:"control_fresh"`
		Pending int    `json:"pending"`
		Status  string `json:"status"`
	}
	code := d.get(d.http, "http://"+v.addr+"/_sensor/healthz", &h)
	if code == 200 && (!h.Ready || h.Status != "ok" || h.Pending != 0) {
		return 0
	}
	return code
}
func (d *splitDrill) startCollector(t *testing.T, v *splitDevice, online bool) {
	v.child = d.launch(t, "fleet", "serve", "sensor", "--node", v.dir, "--key", v.key)
	desired := http.StatusOK
	if !online {
		desired = http.StatusServiceUnavailable
	}
	d.wait(t, 14*time.Second, func() bool {
		if !v.child.alive() {
			t.Fatal("sensor process exited")
		}
		return d.health(v) == desired
	})
}
func (d *splitDrill) business(t *testing.T, v *splitDevice) int {
	if !v.owns() {
		t.Fatal("missing collector lease")
	}
	var data struct {
		Status      string `json:"status"`
		Environment string `json:"environment"`
	}
	code := d.get(d.http, "http://"+v.addr+"/api/status", &data)
	if !v.owns() {
		t.Fatal("collector exited during request")
	}
	if code == 200 && (data.Status != "ok" || data.Environment != "staging") {
		return 0
	}
	return code
}

// A live WAL must be visible here. Immutable readers are unsuitable while
// the owner is running. No row is ever injected or replayed by this test.
func splitRead(ctx context.Context, path string, read func(*sql.Tx) bool) bool {
	dsn, err := sqliteutil.DSN(path, url.Values{"mode": {"ro"}, "_pragma": {"query_only(ON)", "trusted_schema(OFF)", "busy_timeout(1500)", "temp_store(MEMORY)"}})
	if err != nil {
		return false
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return false
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return false
	}
	defer tx.Rollback()
	return read(tx)
}
func (d *splitDrill) queue(v *splitDevice) (map[string]bool, bool) {
	ids := map[string]bool{}
	var n, refusals int
	ok := splitRead(d.ctx, v.path, func(tx *sql.Tx) bool {
		var depth, life int
		if tx.QueryRowContext(d.ctx, `SELECT (SELECT count(*) FROM outbox),
    (SELECT depth FROM outbox_depth WHERE lane='ordinary'),
    (SELECT depth FROM outbox_depth WHERE lane='lifecycle'),capacity_refusals FROM outbox_recovery WHERE id=1`).Scan(&n, &depth, &life, &refusals) != nil ||
			n != depth || life != 0 || refusals < v.stats.Refusals {
			return false
		}
		rows, err := tx.QueryContext(d.ctx, `SELECT id,coalesce(json_extract(payload,'$.passive'),0) FROM outbox WHERE lane='ordinary'
   AND id=json_extract(payload,'$.event_id') AND json_extract(payload,'$.sensor_id')=?
   AND json_extract(payload,'$.transport')='http' AND json_extract(payload,'$.method')='GET'
   AND json_extract(payload,'$.target')='status' AND length(json_extract(payload,'$.evidence'))>0`, v.node+"-http")
		if err != nil {
			return false
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			var passive bool
			if rows.Scan(&id, &passive) != nil || !splitValidID(id) {
				return false
			}
			ids[id] = passive
		}
		return rows.Err() == nil && len(ids) == n
	})
	if ok {
		v.stats.Pending = &n
		v.stats.Peak = max(v.stats.Peak, n)
		v.stats.Refusals = refusals
	}
	return ids, ok
}
func splitValidID(s string) bool {
	id, err := uuid.Parse(s)
	return err == nil && id != uuid.Nil && id.String() == s
}

func (d *splitDrill) sample(t *testing.T, v *splitDevice) {
	initial := v.stats.Refusals
	v.stats.Inputs++
	status := d.business(t, v)
	if status == http.StatusServiceUnavailable {
		v.stats.LiveUnavailable++
	}
	ids, ok := d.queue(v)
	if !ok {
		v.stats.Unknown++
		v.stats.Pending = nil
		t.Fatal("queue unavailable during outage")
	}
	fresh := ""
	for id, passive := range ids {
		old, seen := v.ids[id]
		if seen && passive != old || !seen && fresh != "" {
			v.stats.Unknown++
			t.Fatal("unexpected queue mutation")
		}
		if !seen {
			fresh = id
		}
	}
	if fresh == "" || len(ids) != len(v.ids)+1 || v.stats.Refusals != initial {
		if v.stats.Refusals == initial {
			v.stats.Unknown++
		}
		t.Fatal("one read did not create exactly one persistent ID")
	}
	v.ids = ids
	v.stats.Admitted = len(ids)
	if ids[fresh] {
		v.stats.Passive++
	}
	if status != http.StatusServiceUnavailable || d.health(v) != http.StatusServiceUnavailable {
		t.Fatal("expected degraded response and durable queue")
	}
}

func (d *splitDrill) restart(t *testing.T, v *splitDevice) {
	if !v.child.kill() {
		t.Fatal("collector interruption failed")
	}
	args := []string{"fleet", "doctor", "--node", v.dir, "--key", v.key}
	if !cleanLocalDatabase(v.path) {
		args = append(args, "--recover")
	}
	var offline fleetDeviceReport
	if json.Unmarshal(d.run(t, args...), &offline) != nil || offline.ID != v.node || offline.Pending["sensor"].Ordinary != int64(len(v.ids)) || offline.Pending["sensor"].Lifecycle != 0 {
		t.Fatal("isolated recovery inspection")
	}
	v.stats.Recovered = offline.Recovered
	d.startCollector(t, v, false)
	after, ok := d.queue(v)
	if !ok || !maps.Equal(after, v.ids) {
		t.Fatal("pre-restart persisted IDs did not survive")
	}
	v.stats.Restarted = true
	v.stats.Preserved = len(after)
}

// For each original ID verify request, evidence, node, SIEM offset and
// HTTP session binding, without returning any raw material to the caller.
func (d *splitDrill) events() (map[string]string, int, bool) {
	ids := map[string]string{}
	duplicates := 0
	ok := splitRead(d.ctx, d.db, func(tx *sql.Tx) bool {
		var total, offsets int
		if tx.QueryRowContext(d.ctx, `SELECT (SELECT count(*) FROM events),(SELECT count(*) FROM siem_offsets WHERE kind='interaction')`).Scan(&total, &offsets) != nil {
			return false
		}
		rows, err := tx.QueryContext(d.ctx, `SELECT e.id,ev.node_id FROM events e
  JOIN sessions s ON s.id=e.session_id JOIN requests r ON r.event_id=e.id
  JOIN event_evidence ev ON ev.event_id=e.id JOIN siem_offsets si ON si.kind='interaction' AND si.source_id=e.id
  WHERE s.sensor_id=ev.node_id||'-http' AND s.transport='http' AND e.method='GET' AND e.target='status'
   AND length(ev.sealed)>0 AND length(r.fingerprint)>0 AND si.sequence>0`)
		if err != nil {
			return false
		}
		defer rows.Close()
		for rows.Next() {
			var id, node string
			if rows.Scan(&id, &node) != nil || !splitValidID(id) {
				return false
			}
			if _, exists := ids[id]; exists {
				duplicates++
			}
			ids[id] = node
		}
		return rows.Err() == nil && total == len(ids) && offsets == len(ids)+duplicates
	})
	return ids, duplicates, ok
}

func (d *splitDrill) onlinePair(t *testing.T, before map[string]string) map[string]string {
	for _, v := range d.devices {
		if d.health(v) != 200 || d.business(t, v) != 200 {
			t.Fatal("normal status unavailable with live center")
		}
	}
	after, dup, ok := d.events()
	if !ok || dup != 0 || len(after) != len(before)+2 {
		t.Fatal("normal read reconciliation")
	}
	for id, node := range before {
		if after[id] != node {
			t.Fatal("prior event missing")
		}
	}
	for _, v := range d.devices {
		added := 0
		for id, node := range after {
			if before[id] == "" && v.node == node {
				added++
			}
		}
		ids, ok := d.queue(v)
		if added != 1 || !ok || len(ids) != 0 || v.stats.Refusals != 0 {
			t.Fatal("unconfirmed online read")
		}
	}
	return after
}
func splitDelay(t *testing.T, ctx context.Context, until time.Time) {
	if wait := time.Until(until); wait > 0 {
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			t.Fatal("outage drill canceled")
		}
	}
}
func splitElapsed(start time.Time) *int64 { v := time.Since(start).Milliseconds(); return &v }
func (d *splitDrill) exercise(t *testing.T, outage time.Duration) {
	r := d.result
	r.Phase = "warmup"
	warm := d.onlinePair(t, nil)
	r.Warm = len(warm)
	if d.cold != nil {
		d.coldCheckpoint(t)
	}
	r.Phase = "interrupt_center"
	if !d.center.kill() {
		t.Fatal("center interruption failed")
	}
	d.offline(t)
	down := time.Now()
	steps := int(outage / splitPeriod)
	for tick := 0; tick < steps; tick++ {
		at := down.Add(time.Duration(tick) * splitPeriod)
		splitDelay(t, d.ctx, at)
		r.Phase = "sample_outage"
		d.offline(t)
		for _, v := range d.devices {
			lag := time.Since(at).Milliseconds()
			r.MaxLag = max(r.MaxLag, lag)
			if lag > 5000 {
				t.Fatal("sampling schedule missed")
			}
			d.sample(t, v)
		}
		if tick == steps/2 {
			r.Phase = "restart_collectors"
			for _, v := range d.devices {
				d.restart(t, v)
			}
		}
	}
	splitDelay(t, d.ctx, down.Add(outage))
	r.Phase = "verify_backlog"
	d.offline(t)
	accepted := maps.Clone(warm)
	for _, v := range d.devices {
		ids, ok := d.queue(v)
		if !ok || !maps.Equal(ids, v.ids) || len(ids) != steps || !v.stats.Restarted || v.stats.Preserved < 1 || v.stats.Refusals != 0 || v.stats.Unknown != 0 {
			t.Fatal("incomplete durable backlog")
		}
		for id := range ids {
			if _, overlap := accepted[id]; overlap {
				t.Fatal("duplicate persisted ID")
			}
			accepted[id] = v.node
		}
	}
	r.Phase = "restart_center"
	restart := time.Now()
	r.Held = restart.Sub(down).Milliseconds()
	if r.Held < outage.Milliseconds() {
		t.Fatal("outage shorter than requested")
	}
	if d.cold != nil {
		d.coldRestore(t, down)
	}
	d.center = d.launch(t, d.centerArgs...)
	d.wait(t, 20*time.Second, d.ready)
	r.Ready = splitElapsed(restart)
	if d.cold != nil {
		d.coldAuthorize(t, warm)
	}
	r.Phase = "reconcile"
	d.wait(t, 100*time.Second, func() bool {
		if !d.center.alive() {
			t.Fatal("center stopped during replay")
		}
		empty := true
		for _, v := range d.devices {
			ids, ok := d.queue(v)
			if !ok || v.stats.Refusals != 0 || !v.owns() {
				t.Fatal("queue cannot be verified")
			}
			for id, passive := range ids {
				original, found := v.ids[id]
				if !found || original != passive {
					t.Fatal("unexpected replay item")
				}
			}
			if len(ids) > 0 || d.health(v) != 200 {
				empty = false
			}
		}
		seen, dup, ok := d.events()
		if !ok {
			t.Fatal("invalid central bindings")
		}
		missing, initial, extra := 0, 0, 0
		for id, node := range accepted {
			if seen[id] != node {
				if warm[id] != "" {
					initial++
				} else {
					missing++
				}
			}
		}
		for id, node := range seen {
			if accepted[id] != node {
				extra++
			}
		}
		r.RPO, r.Duplicate, r.Unexpected, r.MissingInitial = &missing, &dup, &extra, &initial
		if dup != 0 || extra != 0 || initial != 0 {
			t.Fatal("unexpected, duplicate or missing warmup ID")
		}
		return empty && missing == 0
	})
	r.Replayed = splitElapsed(restart)
	r.Phase = "verify_new_reads"
	final := d.onlinePair(t, accepted)
	r.New = len(final) - len(accepted)
	r.RTO = splitElapsed(restart)
	r.Total = splitElapsed(down)
	// Check stability again after an idle interval. No new input or explicit
	// replay is supplied by the harness while synchronization catches up.
	r.Phase = "check_stability"
	splitDelay(t, d.ctx, time.Now().Add(6*time.Second))
	seen, dup, ok := d.events()
	if !ok || dup != 0 || !maps.Equal(seen, final) || !d.ready() {
		t.Fatal("unexpected late replay")
	}
	for _, v := range d.devices {
		ids, ok := d.queue(v)
		if !ok || len(ids) > 0 || d.health(v) != 200 || v.stats.Refusals != 0 {
			t.Fatal("residual queue")
		}
	}
	r.Phase = "stop_owned_processes"
	for _, v := range d.devices {
		if !v.child.kill() {
			t.Fatal("collector cleanup")
		}
	}
	if !d.center.kill() {
		t.Fatal("center cleanup")
	}
	r.Phase = "complete"
}
