package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sensor"
	"github.com/Coff0xc/sahara/internal/serviceaccount"
	"github.com/Coff0xc/sahara/internal/store"
)

// Synthetic monitor documents never use a production endpoint or site.
func historyDocument(t *testing.T, at time.Time, pending int, ready bool) []byte {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(sitesRawSample(t, at), &body); err != nil {
		t.Fatal(err)
	}
	body["storage"].(map[string]any)["ready"] = ready
	q := body["readings"].(map[string]any)
	q["queues"].(map[string]any)["pending"] = pending
	if pending >= 100 {
		q["queues"].(map[string]any)["full_lanes"] = 1
	}
	queue := func(depth int) map[string]any {
		return map[string]any{"state": "fresh", "reported_at": at.Unix() - 1, "usage": map[string]any{
			"capacity_per_lane": 100, "ordinary": map[string]int{"depth": depth}, "lifecycle": map[string]int{"depth": 0},
		}}
	}
	node := q["nodes"].(map[string]any)["sensitive-node-id"].(map[string]any)
	node["registration_version"] = 1
	node["queues"] = map[string]any{"http": queue(pending), "ssh": queue(0)}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func historyReply(w http.ResponseWriter, raw []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set(sitesRoleHeader, "monitor")
	w.Header().Set("X-Sahara-Control-Version", control.Version)
	w.Header().Set("X-Sahara-Control-Schema", strconv.Itoa(store.SchemaVersion))
	_, _ = w.Write(raw)
}

func historyFixture(t *testing.T, handler http.HandlerFunc) (historyOptions, siteEndpoint) {
	t.Helper()
	dir := siteSnapshotFolder(t)
	if handler == nil {
		handler = func(http.ResponseWriter, *http.Request) { t.Error("offline path contacted a center") }
	}
	ep := sitesFixture(t, dir, "north", "sa1.read-north."+rand.Text()+rand.Text(), handler)
	return historyOptions{dir: filepath.Join(dir, "history"), key: filepath.Join(dir, "seal.sites-history.key"),
		config: sitesConfigFile(t, dir, ep), every: time.Minute, slots: 10, last: 24, language: "zh"}, ep
}

func historyRun(t *testing.T, o historyOptions, expected error, mode string, more ...string) []byte {
	t.Helper()
	args := []string{"sites-history", mode, "--history", o.dir, "--key", o.key, "--json"}
	if mode != "report" {
		args = append(args, "--config", o.config)
	}
	var out, diag bytes.Buffer
	err := Run(t.Context(), append(args, more...), &out, &diag)
	if !errors.Is(err, expected) || diag.Len() != 0 || (expected != nil && expected != errHistoryReview && out.Len() != 0) {
		t.Fatalf("%s returned %v, expected %v, stdout length %d, stderr length %d", mode, err, expected, out.Len(), diag.Len())
	}
	return out.Bytes()
}

func TestSitesHistoryCommand(t *testing.T) {
	var calls atomic.Int32
	data := historyDocument(t, time.Now(), 0, true)
	o, _ := historyFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "GET" || r.URL.RequestURI() != "/api/v1/health" || r.Header.Get(sitesRoleHeader) != "monitor" {
			t.Error("unexpected monitoring request")
		}
		historyReply(w, data)
	})
	var receipt historyReceipt
	created := historyRun(t, o, nil, "init", "--every", "5m", "--slots", "3")
	if json.Unmarshal(created, &receipt) != nil || receipt.Action != "init" || receipt.Slots != 3 || receipt.Every != 300 || receipt.Review || calls.Load() != 0 {
		t.Fatal("wrong init receipt or network during init")
	}
	historyRun(t, o, errHistoryStore, "init", "--every", "5m")
	var waiting historyReport
	if json.Unmarshal(historyRun(t, o, errHistoryReview, "report"), &waiting) != nil || waiting.Due != 1 || len(waiting.Missing) != 0 || waiting.Recorded != 0 || waiting.Last != 0 || calls.Load() != 0 {
		t.Fatal("open slot miscounted as missing")
	}
	// The loopback leaf certificate deliberately expires within two days.
	sampled := historyRun(t, o, errHistoryReview, "sample")
	if json.Unmarshal(sampled, &receipt) != nil || receipt.Action != "sample" || receipt.Slot != 1 || !receipt.Review || calls.Load() != 1 {
		t.Fatal("missing committed review receipt")
	}
	historyRun(t, o, errHistoryDuplicate, "sample")
	before := storageFiles(t, o.dir)
	o.config = "" // A report needs neither the original profile nor the center.
	out := filepath.Join(filepath.Dir(o.dir), "report.html")
	public := historyRun(t, o, errHistoryReview, "report", "--html", out, "--language", "en")
	var report historyReport
	if json.Unmarshal(public, &report) != nil || report.Recorded != 1 || report.Due != 0 || !report.Review || report.Sites[0].Warning != 1 ||
		report.Sites[0].Points[0].Version != control.Version || report.Sites[0].Points[0].Transition != "baseline" {
		t.Fatal("unexpected initial observation")
	}
	historyRun(t, o, errSitesOutput, "report", "--html", out)
	historyRun(t, o, errSitesOutput, "report", "--html", filepath.Join(o.dir, "misplaced.html"))
	historyRun(t, o, errHistoryUsage, "report", "--through", "2")
	html, err := readUpdateFile(out, 1<<20)
	if err != nil || !bytes.Contains(html, []byte("Sites history")) || !bytes.Contains(html, []byte("default-src 'none'")) {
		t.Fatal("missing protected English report", err)
	}
	if calls.Load() != 1 || !reflect.DeepEqual(before, storageFiles(t, o.dir)) {
		t.Fatal("duplicate or offline review modified samples or contacted center")
	}
	body := string(created) + string(sampled) + string(public) + string(html)
	for _, word := range []string{"membership_hmac", "hmac_sha256", "endpoint_hmac", "trust_hmac", "previous"} {
		if strings.Contains(body, word) {
			t.Fatal("custody field in public output", word)
		}
	}
	for path := range before {
		raw, err := readUpdateFile(path, maxHistoryEntry)
		if err != nil {
			t.Fatal(err)
		}
		body += string(raw)
	}
	for _, word := range []string{"sensitive-node-id", "never-export", "hub.example.invalid", "read-north", "127.0.0.1", "sa1.", "north.pem", "north.token", historyKeyPrefix, "<script", o.dir} {
		if strings.Contains(body, word) {
			t.Fatal("private field persisted or published")
		}
	}
	var help bytes.Buffer
	if err := Run(t.Context(), []string{"sites-history", "--help"}, &help, io.Discard); err != nil || !strings.Contains(help.String(), "--through") || !strings.Contains(help.String(), "不补写") {
		t.Fatal("missing bilingual help", err)
	}
}

func TestSitesHistoryBindingAndVersion(t *testing.T) {
	var calls atomic.Int32
	current := historyDocument(t, time.Now(), 0, true)
	o, ep := historyFixture(t, func(w http.ResponseWriter, r *http.Request) { calls.Add(1); historyReply(w, current) })
	dir := filepath.Dir(o.dir)
	old := sitesFixture(t, dir, "old", "sa1.read-old."+rand.Text()+rand.Text(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set(sitesRoleHeader, "monitor")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(current)
	}))
	bad := sitesFixture(t, dir, "bad", "sa1.read-bad."+rand.Text()+rand.Text(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set(sitesRoleHeader, "monitor")
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Sahara-Control-Version", "private-do-not-copy")
		_, _ = w.Write(current)
	}))
	o.config = sitesConfigFile(t, dir, ep, old, bad)
	historyRun(t, o, nil, "init", "--every", "1m")
	for _, mutate := range []func(*siteEndpoint){
		func(e *siteEndpoint) { e.Alias = "different" },
		func(e *siteEndpoint) { e.Address = "127.0.0.2" },
		func(e *siteEndpoint) { e.Root = old.Root },
	} {
		m := ep
		mutate(&m)
		o.config = sitesConfigFile(t, dir, m, old, bad)
		historyRun(t, o, errHistoryBinding, "sample")
	}
	o.config = sitesConfigFile(t, dir, ep)
	historyRun(t, o, errHistoryBinding, "sample")
	if calls.Load() != 0 {
		t.Fatal("changed bindings reached network")
	}
	// Permit a new monitor token and harmless reordering, but keep plan order.
	ep.Token, ep.Account = "rotated.token", "read-rotated"
	sitesPut(t, dir, ep.Token, []byte("sa1.read-rotated."+rand.Text()+rand.Text()))
	o.config = sitesConfigFile(t, dir, bad, old, ep)
	historyRun(t, o, errHistoryReview, "sample")
	out := historyRun(t, o, errHistoryReview, "report")
	var r historyReport
	if calls.Load() != 3 || json.Unmarshal(out, &r) != nil || len(r.Sites) != 3 || r.Sites[0].Alias != "north" ||
		r.Sites[1].Points[0].Transition != "version_unknown" || r.Sites[1].Points[0].Snapshot == nil ||
		r.Sites[2].Unknown != 1 || r.Sites[2].Points[0].Snapshot != nil || bytes.Contains(out, []byte("private-do-not-copy")) {
		t.Fatal("old or malformed response leaked into comparison")
	}
	for _, pair := range [][2]string{{"", "2"}, {"current", "23"}, {"2.14.0-dev", "023"}, {"2.14.0-dev", "0"}, {"2.14.0-dev", "70000"}} {
		h := http.Header{}
		h.Set("X-Sahara-Control-Version", pair[0])
		h.Set("X-Sahara-Control-Schema", pair[1])
		if new(historyReading).version(h, nil) {
			t.Fatal("uncertain schema accepted")
		}
	}
	h := http.Header{}
	h.Set("X-Sahara-Control-Version", control.Version)
	h.Set("X-Sahara-Control-Schema", strconv.Itoa(store.SchemaVersion))
	if new(historyReading).version(h, siteObject{"pilot_version": json.RawMessage(`"1.2.3"`), "pilot_schema": json.RawMessage("1")}) {
		t.Fatal("contradictory center declarations accepted")
	}
	h.Add("X-Sahara-Control-Version", control.Version)
	if new(historyReading).version(h, nil) {
		t.Fatal("duplicate version accepted")
	}
}

func TestSitesHistoryCollectorCoverage(t *testing.T) {
	root, site := testLocalSite(t)
	cfg, err := site.roleConfig(root, "control")
	if err != nil {
		t.Fatal(err)
	}
	hub, err := control.New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()
	dir := siteSnapshotFolder(t)
	registry := serviceaccount.Registry{StateDir: cfg.StateDir, AuditKey: cfg.AuditKey}
	if _, err := registry.Issue("read-north", "monitor", filepath.Join(dir, "north.token"), time.Hour, time.Now()); err != nil {
		t.Fatal(err)
	}
	ep := sitesFixture(t, dir, "north", "", hub.Handler)
	profile := sitesConfigFile(t, dir, ep)
	targets, err := readSitesProfile(profile)
	if err != nil || len(targets) != 1 || targets[0].failure != "" {
		t.Fatal("synthetic profile", err)
	}
	target := targets[0]
	key := make([]byte, 32)
	for i, role := range []string{"sensor", "terminal"} {
		collector, err := site.roleConfig(root, role)
		if err != nil {
			t.Fatal(err)
		}
		collector.ControlURL = "https://" + target.dial
		collector.ControlPinnedCA = target.ca
		create := sensor.NewHTTP
		if role == "terminal" {
			create = sensor.NewTerminal
		}
		r, err := create(t.Context(), collector)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		if err := r.Synchronize(t.Context()); err != nil {
			t.Fatal(err)
		}
		observed := target.history(t.Context(), key)
		if observed.Site.Snapshot == nil || observed.Site.Snapshot.Readings == nil ||
			observed.Site.Snapshot.Readings.Fresh != int64(i+1) || (observed.Membership != "") != (i == 1) {
			t.Fatal("incomplete queue roster accepted or complete roster lost", role, observed.Site.Issues)
		}
		data, err := json.Marshal(observed)
		if err != nil || bytes.Contains(data, []byte(site.NodeID)) {
			t.Fatal("node identity persisted")
		}
	}
}

func TestSitesHistoryConcurrent(t *testing.T) {
	started := make(chan struct{})
	stop := make(chan struct{})
	raw := historyDocument(t, time.Now(), 0, true)
	var calls atomic.Int32
	o, _ := historyFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(started)
		}
		select {
		case <-stop:
			historyReply(w, raw)
		case <-r.Context().Done():
		}
	})
	historyRun(t, o, nil, "init", "--every", "1m")
	done := make(chan error, 1)
	go func() { _, err := o.sample(t.Context(), time.Now); done <- err }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("first request did not start")
	}
	_, sampleErr := o.sample(t.Context(), time.Now)
	_, reportErr := o.report(t.Context(), time.Now())
	close(stop)
	if err := <-done; err != nil || !errors.Is(sampleErr, errHistoryBusy) || !errors.Is(reportErr, errHistoryBusy) || calls.Load() != 1 {
		t.Fatal("concurrent readers or samplers not excluded", err, sampleErr, reportErr)
	}
	historyRun(t, o, errHistoryDuplicate, "sample")
	// Explicit test clock advances over a slot while the center replays the
	// exact earlier checked_at. No system clock change or background polling.
	future := time.Now().Add(time.Minute)
	e, err := o.sample(t.Context(), func() time.Time { return future })
	if err != nil || e.Sites[0].Site.Status != "unknown" || !slices.Contains(e.Sites[0].Site.Issues, "stale_sample") || e.Sites[0].Site.Snapshot != nil {
		t.Fatal("replayed center timestamp treated as fresh", err)
	}
	if _, err := o.report(t.Context(), time.Now()); !errors.Is(err, errHistoryInput) {
		t.Fatal("local time rollback accepted", err)
	}
}

func syntheticReading(t *testing.T, key []byte, at time.Time, pending int, ready bool) historyReading {
	t.Helper()
	raw := historyDocument(t, at, pending, ready)
	obs := summarizeCenter(raw, at, at.Add(30*24*time.Hour))
	obs.Alias = "north"
	r := historyReading{Site: obs, Version: control.Version, Schema: store.SchemaVersion}
	var body siteObject
	if json.Unmarshal(raw, &body) != nil || obs.Snapshot == nil {
		t.Fatal("invalid synthetic monitor document")
	}
	r.membership(key, obs.Alias, body, obs.Snapshot)
	if r.Membership == "" {
		t.Fatal("complete queue roster not recognized")
	}
	return r
}

// Build a synthetic, elapsed plan through the actual private publisher and
// verify its chain on each offline read. The fixture never polls a live site.
func syntheticHistory(t *testing.T) historyOptions {
	t.Helper()
	o, _ := historyFixture(t, nil)
	base := time.Now().UTC().Truncate(time.Minute).Add(-12 * time.Minute)
	if _, err := o.create(t.Context(), base); err != nil {
		t.Fatal(err)
	}
	l, err := o.open(t.Context(), time.Now(), true)
	if err != nil {
		t.Fatal(err)
	}
	defer l.close()
	for _, slot := range []int{1, 2, 4, 5, 6, 7, 8, 9} {
		at := time.Unix(l.plan.start(slot)+3, 0)
		r := syntheticReading(t, l.key, at, 0, true)
		switch slot {
		case 1:
			r = syntheticReading(t, l.key, at, 8, false)
			r.Site.Snapshot.Readings.Ordinary.Used -= 2
			r.Site.Snapshot.Readings.Ordinary.Remaining += 2
			*r.Site.Snapshot.PrimaryFree += 1500
		case 5:
			r = historyReading{Site: siteObservation{Alias: "north", Status: "unknown", Issues: []string{"authorization_denied"}}}
		case 7, 8:
			r.Schema++
			if slot == 8 {
				r.Membership = historyMAC(l.key, "queue-members/north", "different")
			}
		case 9:
			r.Version, r.Schema = "", 0
		}
		e := &historyEntry{Format: historyEntryV1, Slot: slot, Started: at.Unix(), Finished: at.Unix() + 1, Sites: []historyReading{r}, Previous: l.head()}
		if err := l.publish(t.Context(), e); err != nil {
			t.Fatal("synthetic publication", slot, err)
		}
	}
	return o
}

func TestSitesHistoryTrendsAndGaps(t *testing.T) {
	t.Run("TwoComparableReadings", func(t *testing.T) {
		o, _ := historyFixture(t, nil)
		base := time.Now().UTC().Truncate(time.Minute).Add(-4 * time.Minute)
		if _, err := o.create(t.Context(), base); err != nil {
			t.Fatal(err)
		}
		func() {
			l, err := o.open(t.Context(), time.Now(), true)
			if err != nil {
				t.Fatal(err)
			}
			defer l.close()
			for slot := 1; slot <= 2; slot++ {
				at := time.Unix(l.plan.start(slot), 0)
				r := syntheticReading(t, l.key, at, 0, true)
				e := &historyEntry{Format: historyEntryV1, Slot: slot, Started: at.Unix(), Finished: at.Unix(), Sites: []historyReading{r}, Previous: l.head()}
				if err := l.publish(t.Context(), e); err != nil {
					t.Fatal(err)
				}
			}
		}()
		var r historyReport
		out := historyRun(t, o, nil, "report", "--through", "2")
		if json.Unmarshal(out, &r) != nil || r.Review || r.Recorded != 2 || r.Last != 2 || r.Sites[0].OK != 2 || r.Sites[0].Points[1].Transition != "steady_ok" {
			t.Fatal("failed to isolate comparable historical readings")
		}
		historyRun(t, o, errHistoryReview, "report")
	})
	o := syntheticHistory(t)
	r, err := o.report(t.Context(), time.Now())
	if err != nil || !r.Closed || r.Recorded != 8 || !slices.Equal(r.Missing, []int{3, 10}) || r.Due != 0 || !r.Review {
		t.Fatal("missing intervals misreported", err)
	}
	s := r.Sites[0]
	if s.OK != 6 || s.Unknown != 1 || s.Critical != 1 || s.Recovered != 1 || s.StorageRestored != 1 {
		t.Fatal("incorrect trend totals", s.OK, s.Unknown, s.Critical, s.Recovered, s.StorageRestored)
	}
	for i, transition := range []string{"baseline", "observed_clear", "missing", "after_gap", "unverified", "after_unknown", "version_changed", "limited", "version_unknown", "missing"} {
		p := s.Points[i]
		if p.Transition != transition || (p.Change != nil) != (i == 1 || i == 7) {
			t.Fatal("invalid comparison across a gap, clock or version boundary", i, p.Transition)
		}
	}
	d := s.Points[1].Change
	if d.Storage != "ready_again" || d.Ordinary == nil || *d.Ordinary != 2 || d.Primary == nil || *d.Primary != -1500 || d.Replica != nil ||
		d.Pending == nil || *d.Pending != -8 || d.Full == nil || *d.Full != 0 || !slices.Contains(d.Cleared, "pending") {
		t.Fatal("incorrect signed changes or missing value treated as zero")
	}
	if p := s.Points[7]; p.Change.Pending != nil || !slices.Contains(p.Limits, "collectors_changed") {
		t.Fatal("changed roster compared")
	}
	partial := o
	partial.through, partial.last = 4, 2
	window, err := partial.report(t.Context(), time.Now())
	if err != nil || window.First != 3 || window.Last != 4 || window.Recorded != 1 || !slices.Equal(window.Missing, []int{3}) || window.Sites[0].Recovered != 0 {
		t.Fatal("window skipped missing slot", err)
	}
	partial.through, partial.last = 2, 1
	window, err = partial.report(t.Context(), time.Now())
	if err != nil || !window.Review || window.Sites[0].Recovered != 0 || window.Sites[0].Points[0].Transition != "baseline" {
		t.Fatal("comparison escaped selected window", err)
	}
	var summary bytes.Buffer
	args := []string{"sites-history", "report", "--history", o.dir, "--key", o.key}
	if err := Run(t.Context(), args, &summary, io.Discard); !errors.Is(err, errHistoryReview) ||
		!strings.Contains(summary.String(), "#10  漏采") || strings.Contains(summary.String(), "主库可用") {
		t.Fatal("summary reused a prior observation for the missing last slot")
	}
	summary.Reset()
	if err := Run(t.Context(), append(args, "--through", "2", "--language", "en"), &summary, io.Discard); !errors.Is(err, errHistoryReview) ||
		!strings.Contains(summary.String(), "Events 20/100 (Δ +2)") || !strings.Contains(summary.String(), "Pending 0 (Δ -8)") {
		t.Fatal("report summary omitted signed changes", err)
	}
	if _, err := o.sample(t.Context(), time.Now); !errors.Is(err, errHistoryEnded) {
		t.Fatal("expired plan accepted a new reading", err)
	}
	key := make([]byte, 32)
	now := time.Now()
	a, b := syntheticReading(t, key, now.Add(-time.Minute), 0, true), syntheticReading(t, key, now, 0, true)
	p := historyPoint{}
	p.compare(&a, &b)
	if p.Transition != "steady_ok" || p.Change.Pending == nil || *p.Change.Pending != 0 {
		t.Fatal("healthy stable interval lost")
	}
	over := syntheticReading(t, key, now, 150, true)
	if over.Site.Status != "critical" || !slices.Contains(over.Site.Issues, "queue_full") || *over.Site.Snapshot.Readings.Full != 1 {
		t.Fatal("pre-existing over-capacity work lost from history")
	}
	for _, tc := range []struct {
		reason string
		mutate func(*historyReading)
	}{
		{"queue_unconfirmed", func(r *historyReading) { r.Membership = "" }},
		{"heartbeat_overlap", func(r *historyReading) { r.Oldest = a.Newest }},
		{"quota_changed", func(r *historyReading) {
			r.Site.Snapshot.Readings.Agent.Limit++
			r.Site.Snapshot.Readings.Agent.Remaining++
		}},
		{"storage_policy_changed", func(r *historyReading) { r.Site.Snapshot.Minimum++ }},
	} {
		b := syntheticReading(t, key, now, 0, true)
		tc.mutate(&b)
		p := historyPoint{}
		p.compare(&a, &b)
		if p.Transition != "limited" || !slices.Contains(p.Limits, tc.reason) || len(p.Change.Cleared) > 0 ||
			(tc.reason == "queue_unconfirmed" || tc.reason == "heartbeat_overlap") && p.Change.Pending != nil ||
			tc.reason == "quota_changed" && p.Change.Agent != nil || tc.reason == "storage_policy_changed" && p.Change.Storage != "not_comparable" {
			t.Fatal("incompatible values compared", tc.reason)
		}
	}
}

func TestSitesHistoryCustodyAndBounds(t *testing.T) {
	for _, tail := range [][]string{{"--last", "0"}, {"--last", "169"}, {"--through", "-1"}, {"--language", "de"}, {"--json", "--json"}, {"--config", "other"}, {"--through", "1", "--through", "1"}, {"--url", "unknown"}} {
		_, err := parseHistoryOptions(append([]string{"report", "--history", "d", "--key", "k"}, tail...))
		if !errors.Is(err, errHistoryUsage) {
			t.Fatal("invalid report flags accepted", tail)
		}
	}
	for _, tail := range [][]string{{}, {"--every", "0m"}, {"--every", "90s"}, {"--every", "25h"}, {"--every", "1m", "--slots", "1"}, {"--every", "5m", "--slots", "1009"}} {
		_, err := parseHistoryOptions(append([]string{"init", "--history", "d", "--key", "k", "--config", "c"}, tail...))
		if !errors.Is(err, errHistoryUsage) {
			t.Fatal("invalid plan accepted", tail)
		}
	}
	fresh, _ := historyFixture(t, nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := fresh.create(ctx, time.Now()); !errors.Is(err, context.Canceled) {
		t.Fatal("cancel ignored", err)
	}
	for _, path := range []string{fresh.dir, fresh.key} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("cancelled init produced files")
		}
	}
	o := syntheticHistory(t)
	nested := fresh
	nested.dir = filepath.Join(o.dir, "nested")
	historyRun(t, nested, errHistoryStore, "init", "--every", "5m")
	nested = fresh
	nested.key = filepath.Join(o.dir, "nested.sites-history.key")
	historyRun(t, nested, errHistoryStore, "init", "--every", "5m")
	historyRun(t, fresh, nil, "init", "--every", "24h", "--slots", "1008")
	historyRun(t, fresh, errSitesOutput, "report", "--html", filepath.Join(o.dir, "other.html"))
	wrong := o
	wrong.key = fresh.key
	historyRun(t, wrong, errHistoryInput, "report")
	// A valid sample must not be substituted even if outside the review window.
	path := filepath.Join(o.dir, historySampleName(1))
	raw, err := readUpdateFile(path, maxHistoryEntry)
	if err != nil {
		t.Fatal(err)
	}
	tampered := bytes.Replace(raw, []byte(`"retained":18`), []byte(`"retained":17`), 1)
	if bytes.Equal(raw, tampered) || os.WriteFile(path, tampered, 0600) != nil {
		t.Fatal("unable to alter synthetic record")
	}
	historyRun(t, o, errHistoryInput, "report", "--last", "1")
	historyRun(t, o, errHistoryInput, "sample")
	// Simulate a missing interior entry by creating a separate copy. Never
	// delete an original record. The next link must fail verification.
	gap := syntheticHistory(t)
	copied := filepath.Join(filepath.Dir(gap.dir), "copy")
	if err := privatefile.Mkdir(copied); err != nil {
		t.Fatal(err)
	}
	for name := range storageFiles(t, gap.dir) {
		if filepath.Base(name) == historySampleName(2) {
			continue
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		sitesPut(t, copied, filepath.Base(name), raw)
	}
	gap.dir = copied
	historyRun(t, gap, errHistoryInput, "report")
	sitesPut(t, fresh.dir, "unexpected.txt", []byte("untrusted"))
	historyRun(t, fresh, errHistoryInput, "report")
	// An advisory lock does not prevent an external editor from altering the
	// plan or a prior sample while this program is preparing a new entry.
	for _, change := range []string{historyPlanName, historySampleName(1)} {
		pending, _ := historyFixture(t, nil)
		base := time.Now().UTC().Truncate(time.Minute).Add(-3 * time.Minute)
		if _, err := pending.create(t.Context(), base); err != nil {
			t.Fatal(err)
		}
		func() {
			l, err := pending.open(t.Context(), time.Now(), true)
			if err != nil {
				t.Fatal(err)
			}
			defer l.close()
			entry := func(slot int) *historyEntry {
				at := time.Unix(l.plan.start(slot), 0)
				r := syntheticReading(t, l.key, at, 0, true)
				return &historyEntry{Format: historyEntryV1, Slot: slot, Started: at.Unix(), Finished: at.Unix(), Sites: []historyReading{r}, Previous: l.head()}
			}
			if err := l.publish(t.Context(), entry(1)); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(pending.dir, change)
			raw, err := readUpdateFile(path, maxHistoryEntry)
			info, statErr := os.Stat(path)
			if err != nil || statErr != nil || len(raw) == 0 {
				t.Fatal("cannot read synthetic custody file")
			}
			// Preserve length and restore mtime. The changed bytes must be
			// detected even when coarse filesystem metadata is identical.
			raw[len(raw)-3] = 'x'
			if err := os.WriteFile(path, raw, 0600); err != nil || os.Chtimes(path, info.ModTime(), info.ModTime()) != nil {
				t.Fatal("cannot alter synthetic custody file")
			}
			if err := l.publish(t.Context(), entry(2)); !errors.Is(err, errHistoryPublish) {
				t.Fatal("publication accepted changed custody material", err)
			}
			if _, err := os.Lstat(filepath.Join(pending.dir, historySampleName(2))); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("published another record on an unverified history")
			}
		}()
	}
}

func TestSitesHistoryPage(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON for offline browser verification")
	}
	o := syntheticHistory(t)
	dir := siteSnapshotFolder(t)
	zh, en := filepath.Join(dir, "zh.html"), filepath.Join(dir, "en.html")
	historyRun(t, o, errHistoryReview, "report", "--html", zh)
	historyRun(t, o, errHistoryReview, "report", "--language", "en", "--html", en)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, "-I", "-B", "-X", "utf8", "-c", `
import os, sys
from pathlib import Path
from playwright.sync_api import sync_playwright

with sync_playwright() as runner:
    browser = runner.chromium.launch(
        executable_path=os.getenv("SAHARA_UI_CHROMIUM"),
        args=["--disable-background-networking","--disable-component-update","--disable-sync",
              "--no-proxy-server","--host-resolver-rules=MAP * ~NOTFOUND"])
    try:
        for width in [1440, 390, 320]:
            mobile = width < 600
            context = browser.new_context(viewport={"width":width,"height":900}, offline=True,
                is_mobile=mobile,has_touch=mobile,java_script_enabled=False,service_workers="block")
            context.route("**/*",lambda route: route.abort())
            page = context.new_page()
            page.set_default_timeout(4000)
            requests=[]
            page.on("request",lambda request:requests.append(request.url))
            for path,lang,title,changes in [(sys.argv[1],"zh-CN","多中心巡检历史",["本次转为正常","漏采后首次读数","重新获得读数","版本或架构变化","版本未确认"]),
                                           (sys.argv[2],"en","Sites history",["Observed return to OK","After a gap","Visible again","Version or schema changed","Version unconfirmed"])]:
                page.set_content(Path(path).read_text(encoding="utf-8"))
                assert page.locator("html").get_attribute("lang")==lang
                assert page.locator("h1").inner_text()==title
                assert page.locator("script,iframe,link,img,a,form,object").count()==0
                assert page.locator("html").evaluate("e => e.scrollWidth <= window.innerWidth")
                assert page.locator(".timeline i").count()==10
                assert page.locator(".timeline .missing").count()==2
                assert page.locator("tbody tr").count()==10
                assert page.locator("tbody tr").nth(1).inner_text().count("Δ -8")==1
                assert page.locator("tbody tr").nth(2).inner_text().count("Δ")==0
                text=page.locator("article").inner_text()
                assert "sensitive-node-id" not in text and "never-export" not in text
                for change in changes:
                    assert change in text,change
                if mobile:
                    assert page.locator(".scroll").evaluate("e => e.scrollWidth > e.clientWidth")
                    page.locator(".scroll").evaluate("e => e.scrollLeft = e.scrollWidth")
                    assert page.locator("thead th").last.bounding_box()["x"] < width
            assert not requests, requests
            context.close()
    finally:
        browser.close()
`, zh, en)
	configureSiteCommand(cmd)
	cmd.Env = append(os.Environ(), "TMP="+dir, "TEMP="+dir, "TMPDIR="+dir, "PYTHONIOENCODING=utf-8")
	if raw, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("offline history page: %v\n%s", err, raw)
	}
}
