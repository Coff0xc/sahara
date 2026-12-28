package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/serviceaccount"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/testutil"
)

func sitesRawSample(t *testing.T, now time.Time) []byte {
	t.Helper()
	data := `{"checked_at":STAMP,"retention_archive_required":false,
 "control_backup":{"state":"recorded","verified_at":STAMP},
 "storage":{"ready":true,"primary_readable":true,"replica_configured":false,"replica_ready":false,"primary_free_bytes":345678,"replica_free_bytes":null,"minimum_free_bytes":1000},
 "readings":{"ordinary":{"capacity":100,"remaining":80,"retained":20},"agent":{"capacity":200,"remaining":198,"retained":2},
 "ssh_lifecycle":{"capacity":300,"remaining":297,"retained":3},
 "offline_nodes":0,"paused_nodes":0,"dead_letters":0,"retraction_failed":0,
 "queues":{"fresh":2,"stale":0,"unknown":0,"pending":0,"full_lanes":0},
 "nodes":{"sensitive-node-id":{"private":"never-export","details":"<script>secret</script>"}}}}`
	return []byte(strings.ReplaceAll(data, "STAMP", strconv.FormatInt(now.Unix(), 10)))
}

func TestSitesStatusSamples(t *testing.T) {
	now := time.Now()
	raw := sitesRawSample(t, now)
	check := func(in []byte, status, issue string) siteObservation {
		t.Helper()
		sample := summarizeCenter(in, now, now.Add(30*24*time.Hour))
		if sample.Status != status || (issue != "" && !strings.Contains(strings.Join(sample.Issues, ","), issue)) {
			t.Fatal(status, issue, sample.Status, sample.Issues)
		}
		body, _ := json.Marshal(sample)
		if bytes.Contains(body, []byte("sensitive")) || bytes.Contains(body, []byte("never-export")) {
			t.Fatal("sensitive source fields escaped")
		}
		return sample
	}
	check(raw, "ok", "")
	check(sitesRawSample(t, now.Add(-121*time.Second)), "unknown", "stale_sample")
	check(sitesRawSample(t, now.Add(90*time.Second)), "unknown", "stale_sample")
	replace := func(before, after string) []byte { return bytes.Replace(raw, []byte(before), []byte(after), 1) }
	cases := []struct{ a, b, status, code string }{
		{`"ready":true`, `"ready":true,"ready":false`, "unknown", "invalid_response"},
		{`"ready":true`, `"ready":false`, "critical", "storage_unavailable"},
		{`"primary_readable":true`, `"primary_readable":false`, "unknown", "invalid_response"},
		{`"fresh":2`, `"fresh":null`, "unknown", "invalid_response"},
		{`"fresh":2`, `"fresh":1`, "unknown", "invalid_response"},
		{`"fresh":2`, `"fresh":0`, "warning", "no_collectors"},
		{`"pending":0`, `"pending":10`, "warning", "pending"},
		{`"pending":0,"full_lanes":0`, `"pending":100,"full_lanes":1`, "critical", "queue_full"},
		{`"dead_letters":0`, `"dead_letters":10`, "warning", "notification_failed"},
		{`"dead_letters":0,`, "", "unknown", "invalid_response"},
		{`"remaining":80,"retained":20`, `"remaining":0,"retained":100`, "critical", "events_full"},
		{`"remaining":80,"retained":20`, `"remaining":20,"retained":80`, "warning", "events_high"},
		{`"remaining":80`, `"remaining":1`, "unknown", "invalid_response"},
		{`"remaining":297,"retained":3`, `"remaining":0,"retained":300`, "critical", "ssh_full"},
		{`"remaining":198,"retained":2`, `"remaining":0,"retained":200`, "critical", "agent_full"},
		{`"offline_nodes":0`, `"offline_nodes":2`, "unknown", "invalid_response"},
		{`"retention_archive_required":false`, `"retention_archive_required":true`, "warning", "archive_required"},
	}
	for _, c := range cases {
		check(replace(c.a, c.b), c.status, c.code)
	}
	part := check(replace(`"fresh":2,"stale":0`, `"fresh":0,"stale":2`), "warning", "queue_incomplete")
	if part.Snapshot == nil || part.Snapshot.Readings.Pending != nil || part.Snapshot.Readings.Full != nil {
		t.Fatal("missing telemetry counted as zero")
	}
	partial := check(replace(`"readings":{`, `"readings":null,"ignore":{`), "unknown", "query_failed")
	if partial.Snapshot == nil || partial.Snapshot.Readings != nil {
		t.Fatal("partial readings invented")
	}
}

func sitesPut(t *testing.T, dir, name string, raw []byte) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := privatefile.WriteExclusive(path, raw); err != nil {
		t.Fatal(err)
	}
	return path
}

func sitesConfigFile(t *testing.T, dir string, eps ...siteEndpoint) string {
	t.Helper()
	raw, err := json.Marshal(sitesProfile{Format: sitesFormat, Sites: eps})
	if err != nil {
		t.Fatal(err)
	}
	return sitesPut(t, dir, rand.Text()+".sites.json", raw)
}

func sitesFixture(t *testing.T, dir, alias, token string, h http.Handler) siteEndpoint {
	t.Helper()
	ca, pair := testutil.FleetTLS(t, time.Now())
	srv := httptest.NewUnstartedServer(h)
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	port := strings.TrimPrefix(srv.URL, "https://127.0.0.1:")
	ep := siteEndpoint{Alias: alias, Origin: "https://hub.example.invalid:" + port, Address: "127.0.0.1", Root: alias + ".pem", Token: alias + ".token", Account: "read-" + alias, Timeout: 4}
	sitesPut(t, dir, ep.Root, ca)
	if token != "" {
		sitesPut(t, dir, ep.Token, []byte(token+"\n"))
	}
	return ep
}

func TestSitesStatusActualMonitor(t *testing.T) {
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
	issue := func(id, role, name string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if _, err := registry.Issue(id, role, path, time.Hour, time.Now()); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(raw))
	}
	monitor := issue("read-first", "monitor", "first.token")
	siem := issue("read-second", "siem", "second.token")
	checkHeader := func(token string, code int, roles ...string) {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/v1/health", nil)
		req.Header.Add("Authorization", "Bearer "+token)
		for _, role := range roles {
			req.Header.Add(sitesRoleHeader, role)
		}
		w := httptest.NewRecorder()
		hub.Handler.ServeHTTP(w, req)
		confirmed := w.Header().Get(sitesRoleHeader)
		if w.Code != code || (code == 200 && len(roles) == 1) != (confirmed == "monitor") {
			t.Fatal("role verification", w.Code, code)
		}
		v, schema := w.Header().Get("X-Sahara-Control-Version"), w.Header().Get("X-Sahara-Control-Schema")
		if confirmed == "monitor" {
			if v != control.Version || schema != strconv.Itoa(store.SchemaVersion) || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("missing private monitor version or cache control")
			}
		} else if v != "" || schema != "" {
			t.Fatal("version visible outside explicit monitor authorization")
		}
	}
	checkHeader(monitor, 200)
	checkHeader(cfg.AdminToken, 200)
	checkHeader(monitor, 200, "monitor")
	checkHeader(cfg.AdminToken, 401, "monitor")
	checkHeader(siem, 401, "monitor")
	for _, bad := range []string{"", "Monitor", "monitor,monitor", "siem", "invalid"} {
		checkHeader(monitor, 401, bad)
	}
	checkHeader(monitor, 401, "monitor", "monitor")
	checkHeader(cfg.AdminToken, 401, "monitor", "siem")
	for _, endpoint := range []struct{ path, token, role string }{
		{"/metrics", monitor, "monitor"}, {"/api/v1/events/siem", siem, "siem"},
	} {
		req := httptest.NewRequest(http.MethodGet, endpoint.path, nil)
		req.Header.Set(sitesRoleHeader, endpoint.role)
		req.Header.Set("Authorization", "Bearer "+endpoint.token)
		w := httptest.NewRecorder()
		hub.Handler.ServeHTTP(w, req)
		if w.Header().Get(sitesRoleHeader) != endpoint.role || w.Header().Get("X-Sahara-Control-Version") != "" ||
			w.Header().Get("X-Sahara-Control-Schema") != "" || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("metadata escaped the monitor health route", endpoint.path)
		}
	}
	for _, extra := range []string{"", "Bearer " + monitor, "Bearer " + cfg.AdminToken} {
		req := httptest.NewRequest("GET", "/api/v1/health", nil)
		req.Header.Set(sitesRoleHeader, "monitor")
		req.Header.Add("Authorization", "Bearer "+monitor)
		req.Header.Add("Authorization", extra)
		w := httptest.NewRecorder()
		hub.Handler.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized || w.Header().Get(sitesRoleHeader) != "" {
			t.Fatal("ambiguous credentials accepted")
		}
	}
	var redirected, accepted atomic.Int32
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirected.Add(1) }))
	defer redirect.Close()
	center := sitesFixture(t, dir, "first", "", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.RequestURI() != "/api/v1/health" || r.Header.Get(sitesRoleHeader) != "monitor" || r.Header.Get("Authorization") != "Bearer "+monitor {
			t.Error("wrong monitor request")
		}
		accepted.Add(1)
		hub.Handler.ServeHTTP(w, r)
	}))
	denied := sitesFixture(t, dir, "second", "", hub.Handler)
	redir := sitesFixture(t, dir, "third", "sa1.read-third."+rand.Text()+rand.Text(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, redirect.URL, http.StatusTemporaryRedirect)
	}))
	slow := sitesFixture(t, dir, "fourth", "sa1.read-fourth."+rand.Text()+rand.Text(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(4 * time.Second):
		}
	}))
	slow.Timeout = 1
	untrusted := sitesFixture(t, dir, "fifth", "sa1.read-fifth."+rand.Text()+rand.Text(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("untrusted TLS received credentials") }))
	untrusted.Root = center.Root
	old := sitesFixture(t, dir, "sixth", "sa1.read-sixth."+rand.Text()+rand.Text(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("never-export")) }))
	missing := sitesFixture(t, dir, "seventh", "", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("missing key reached server") }))
	cfgPath := sitesConfigFile(t, dir, center, denied, redir, slow, untrusted, old, missing)
	html := filepath.Join(dir, "private.html")
	t.Setenv("HTTPS_PROXY", redirect.URL)
	t.Setenv("TRAP_ADMIN_TOKEN", cfg.AdminToken)
	var out, diag bytes.Buffer
	args := []string{"sites-status", "--config", cfgPath, "--html", html, "--json"}
	if err := Run(t.Context(), args, &out, &diag); !errors.Is(err, errSitesAttention) {
		t.Fatal(err)
	}
	var report sitesReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil || len(report.Sites) != 7 || report.Unknown != 6 || report.Warning != 1 || report.OK != 0 {
		t.Fatal("unexpected report", err, out.String())
	}
	for i, expected := range []string{"offline", "authorization_denied", "redirect_refused", "timeout", "tls_untrusted", "role_unconfirmed", "token_invalid"} {
		if !strings.Contains(strings.Join(report.Sites[i].Issues, ","), expected) {
			t.Fatal("unexpected center status", i, report.Sites[i].Issues)
		}
	}
	if accepted.Load() != 1 || redirected.Load() != 0 || report.Sites[0].Snapshot.Readings.Pending != nil {
		t.Fatal("network isolation or queue state lost")
	}
	body, err := readUpdateFile(html, 256<<10)
	if err != nil || !bytes.Contains(body, []byte("多中心运行快照")) || !bytes.Contains(body, []byte("未确认监控身份")) || !bytes.Contains(body, []byte("default-src 'none'")) {
		t.Fatal("missing safe static report", err)
	}
	for _, value := range []string{"<script", "never-export", monitor, siem, cfg.AdminToken, cfg.AuditKey, dir, site.NodeID, "sa1.", "hub.example.invalid", "read-first", "127.0.0.1", "first.pem", "first.token"} {
		if strings.Contains(out.String()+diag.String()+string(body), value) {
			t.Fatal("sensitive information or untrusted text in report")
		}
	}
	if err := Run(t.Context(), args, io.Discard, io.Discard); !errors.Is(err, errSitesOutput) || accepted.Load() != 1 {
		t.Fatal("existing HTML not preserved")
	}
	history := historyOptions{config: sitesConfigFile(t, dir, center), dir: filepath.Join(dir, "history"),
		key: filepath.Join(dir, "local.sites-history.key"), every: time.Minute, slots: 3, last: 3}
	if _, err := history.create(t.Context(), time.Now()); err != nil || accepted.Load() != 1 {
		t.Fatal("offline initialization", err)
	}
	if _, err := history.sample(t.Context(), time.Now); err != nil || accepted.Load() != 2 {
		t.Fatal("authorized history sampling", err)
	}
	stored, err := history.report(t.Context(), time.Now())
	if err != nil || !stored.Review || stored.Recorded != 1 || stored.Sites[0].Points[0].Version != control.Version ||
		stored.Sites[0].Points[0].Schema != store.SchemaVersion || stored.Sites[0].Points[0].Snapshot.Readings.Pending != nil || accepted.Load() != 2 {
		t.Fatal("history lost the center version or treated missing queues as empty", err)
	}
	if _, err := registry.Revoke("read-first", time.Now()); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := Run(t.Context(), []string{"sites-status", "--config", sitesConfigFile(t, dir, center), "--json"}, &out, io.Discard); !errors.Is(err, errSitesAttention) || !strings.Contains(out.String(), "authorization_denied") {
		t.Fatal("revoked account accepted", err)
	}
}

func TestSitesStatusRejectsUnsafeProfileBeforeNetwork(t *testing.T) {
	dir := siteSnapshotFolder(t)
	var calls atomic.Int32
	ep := sitesFixture(t, dir, "one", "sa1.read-one."+rand.Text()+rand.Text(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	for _, change := range []func(*siteEndpoint){
		func(e *siteEndpoint) { e.Origin += "/metrics" },
		func(e *siteEndpoint) { e.Origin = "http://127.0.0.1" },
		func(e *siteEndpoint) { e.Origin = "https://127.0.0.2" },
		func(e *siteEndpoint) { e.Alias = "<b>name</b>" },
		func(e *siteEndpoint) { e.Address = "localhost" },
		func(e *siteEndpoint) { e.Address = "169.254.169.254" },
		func(e *siteEndpoint) { e.Address = "0.0.0.0" },
		func(e *siteEndpoint) { e.Address = "0.0.0.1" },
		func(e *siteEndpoint) { e.Address = "240.1.1.1" },
		func(e *siteEndpoint) { e.Account = " service" },
		func(e *siteEndpoint) { e.Account = e.Alias },
		func(e *siteEndpoint) { e.Timeout = 0 },
		func(e *siteEndpoint) { e.Token = "../one.token" },
		func(e *siteEndpoint) { e.Root = filepath.Join(dir, e.Root) },
	} {
		copyEP := ep
		change(&copyEP)
		if _, err := readSitesProfile(sitesConfigFile(t, dir, copyEP)); err == nil {
			t.Fatal("unsafe profile accepted")
		}
	}
	if _, err := readSitesProfile(sitesConfigFile(t, dir, ep, ep)); err == nil {
		t.Fatal("duplicate alias")
	}
	valid := sitesConfigFile(t, dir, ep)
	for _, args := range [][]string{{"--config", valid, "--config", valid}, {"--config", valid, "--json", "--json"}, {"--config", valid, "--url", ep.Origin}} {
		var out bytes.Buffer
		if err := runSitesStatus(t.Context(), args, &out, &out); !errors.Is(err, errSitesInput) || out.Len() != 0 {
			t.Fatal("ambiguous or arbitrary arguments accepted")
		}
	}
	other := sitesFixture(t, dir, "other", "", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	raw, err := os.ReadFile(filepath.Join(dir, ep.Token))
	if err != nil {
		t.Fatal(err)
	}
	other.Account = ep.Account
	sitesPut(t, dir, other.Token, raw)
	if _, err := readSitesProfile(sitesConfigFile(t, dir, ep, other)); err == nil {
		t.Fatal("duplicate secret")
	}
	for _, input := range []string{`{"format":"a","format":"b","sites":[]}`, `{"format":"sahara-sites-v1","sites":[],"url":"bad"}`} {
		if _, err := readSitesProfile(sitesPut(t, dir, rand.Text()+".sites.json", []byte(input))); err == nil {
			t.Fatal("untrusted file")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := runSitesStatus(ctx, []string{"--config", sitesConfigFile(t, dir, ep)}, io.Discard, io.Discard); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if calls.Load() != 0 {
		t.Fatal("unexpected network activity")
	}
}

func TestSitesStatusHealthyAndBounded(t *testing.T) {
	dir := siteSnapshotFolder(t)
	var mode atomic.Int32
	sample := sitesRawSample(t, time.Now())
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set(sitesRoleHeader, "monitor")
		switch mode.Load() {
		case 1:
			w.Header().Add(sitesRoleHeader, "monitor")
		case 2:
			w.Header().Set("Content-Encoding", "gzip")
		case 3:
			w.Header().Set("Trailer", sitesRoleHeader)
		case 4:
			w.Header().Set("Content-Length", strconv.Itoa(maxHealthDocument+1))
			return
		case 5:
			w.(http.Flusher).Flush()
			_, _ = io.WriteString(w, strings.Repeat(" ", maxHealthDocument+1))
			return
		case 6:
			w.WriteHeader(http.StatusTooManyRequests)
			return
		case 7:
			w.Header().Set("Content-Type", "text/html")
		case 8:
			w.Header().Add("Content-Type", "text/plain")
		}
		_, _ = w.Write(sample)
	}))
	defer srv.Close()
	ep := siteEndpoint{Alias: "west", Origin: srv.URL, Address: "127.0.0.1", Root: "root.pem", Token: "watch.token", Account: "watch", Timeout: 4}
	sitesPut(t, dir, ep.Root, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))
	sitesPut(t, dir, ep.Token, []byte("sa1.watch."+rand.Text()+rand.Text()+"\r\n"))
	profile := sitesConfigFile(t, dir, ep)
	var out bytes.Buffer
	if err := Run(t.Context(), []string{"sites-status", "--config", profile}, &out, io.Discard); err != nil || !strings.Contains(out.String(), "正常 1") || !strings.Contains(out.String(), "本次采样未见异常") {
		t.Fatal("healthy CLI", err, out.String())
	}
	targets, err := readSitesProfile(profile)
	if err != nil {
		t.Fatal(err)
	}
	for i, issue := range []string{"role_unconfirmed", "invalid_response", "invalid_response", "invalid_response", "invalid_response", "rate_limited", "invalid_response", "invalid_response"} {
		mode.Store(int32(i + 1))
		s := targets[0].observe(t.Context())
		if s.Status != "unknown" || len(s.Issues) != 1 || s.Issues[0] != issue || s.Snapshot != nil {
			t.Fatal("unexpected upstream response accepted", i, s.Status, s.Issues)
		}
	}
	bad := ep
	bad.Root = "missing.pem"
	incomplete, err := readSitesProfile(sitesConfigFile(t, dir, bad))
	if err != nil || incomplete[0].failure != "ca_invalid" {
		t.Fatal("missing root", err)
	}
	if err := os.Link(filepath.Join(dir, ep.Token), filepath.Join(dir, "copy.token")); err == nil {
		linked, err := readSitesProfile(profile)
		if err != nil || linked[0].failure != "token_invalid" {
			t.Fatal("hard-linked token", err)
		}
	}
	// Simulate a directory replacement between the output preflight and the
	// end of a slow observation. Neither directory may receive the report.
	first := filepath.Join(dir, "reports")
	previous := filepath.Join(dir, "reports-prior")
	if err := privatefile.Mkdir(first); err != nil {
		t.Fatal(err)
	}
	output, err := planSitesOutput(filepath.Join(first, "changed.html"))
	if err != nil || os.Rename(first, previous) != nil || privatefile.Mkdir(first) != nil {
		t.Fatal("could not prepare a synthetic directory replacement")
	}
	if err := output.write(t.Context(), []byte("synthetic report")); !errors.Is(err, errSitesOutput) {
		t.Fatal("replaced report destination accepted", err)
	}
	for _, parent := range []string{first, previous} {
		if _, err := os.Lstat(filepath.Join(parent, "changed.html")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("report written despite an unconfirmed destination")
		}
	}
}

func TestSitesStatusPage(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON for offline browser verification")
	}
	now := time.Now().UTC()
	raw := sitesRawSample(t, now)
	view := func(alias string, raw []byte) siteObservation {
		s := summarizeCenter(raw, now, now.Add(30*24*time.Hour))
		s.Alias = alias
		return s
	}
	sites := []siteObservation{
		view("west", raw),
		view("east", bytes.Replace(raw, []byte(`"pending":0`), []byte(`"pending":1`), 1)),
		view(strings.Repeat("n", 32), bytes.Replace(raw, []byte(`"remaining":80,"retained":20`), []byte(`"remaining":0,"retained":100`), 1)),
		{Alias: "south", Status: "unknown", Issues: []string{"timeout"}},
	}
	data, err := (sitesReport{Generated: now, Sites: sites, OK: 1, Critical: 1, Warning: 1, Unknown: 1}).html()
	if err != nil {
		t.Fatal(err)
	}
	work := siteSnapshotFolder(t)
	path := sitesPut(t, work, "offline.html", data)
	script, err := filepath.Abs(filepath.Join("testdata", "sites_status.py"))
	if err != nil {
		t.Fatal("test script location unavailable")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, "-I", "-B", "-X", "utf8", script, path)
	configureSiteCommand(cmd)
	cmd.Dir = work
	cmd.Env = append(os.Environ(), "TMP="+work, "TEMP="+work, "TMPDIR="+work)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("offline dashboard: %v\n%s", err, out)
	}
}
