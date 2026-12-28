package app

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/fleet"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/testutil"
)

type adminFixture struct {
	fleetAdmin
	root, token, certFile, keyFile string
	input                          fleetPlanInput
	identities                     []string
}

func (f *adminFixture) put(t *testing.T, name string, raw []byte) string {
	t.Helper()
	path := filepath.Join(f.root, name)
	if err := privatefile.WriteExclusive(path, raw); err != nil {
		t.Fatal(err)
	}
	return path
}

func newAdminFixture(t *testing.T) *adminFixture {
	t.Helper()
	f := &adminFixture{root: siteSnapshotFolder(t), token: drillSecret()}
	ca, pair := testutil.FleetTLS(t, time.Now())
	key, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	f.ca = ca
	f.caFile = f.put(t, "root.pem", ca)
	f.certFile = f.put(t, "leaf.pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]}))
	f.keyFile = f.put(t, "leaf.key", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}))
	f.tokenFile = f.put(t, "admin.token", []byte(f.token+"\r\n"))
	f.dir = filepath.Join(f.root, "batch")
	f.input = fleetPlanInput{Format: fleet.PlanFormat, Minutes: 30}
	for _, id := range []string{"station-a", "station-b"} {
		key := filepath.Join(f.root, id+".key")
		var out bytes.Buffer
		var public struct{ Recipient string }
		if err := Run(t.Context(), []string{"fleet", "keygen", "--key", key}, &out, io.Discard); err != nil || json.Unmarshal(out.Bytes(), &public) != nil || !fleet.ValidRecipient(public.Recipient) {
			t.Fatal("keygen failed", err)
		}
		identity, err := readUpdateFile(key, 129)
		if err != nil {
			t.Fatal(err)
		}
		f.identities = append(f.identities, strings.TrimSpace(string(identity)))
		f.input.Nodes = append(f.input.Nodes, fleet.Target{ID: id, Recipient: public.Recipient, Label: "合成测试 " + id})
	}
	plan, err := json.MarshalIndent(f.input, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	f.planFile = f.put(t, "plan.json", plan)
	return f
}

func (f *adminFixture) start(t *testing.T) *control.Server {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	cfg := config.Defaults()
	cfg.StateDir = filepath.Join(t.TempDir(), "control")
	cfg.ControlTLSCert, cfg.ControlTLSKey = f.certFile, f.keyFile
	cfg.AdminToken = f.token
	cfg.AuditKey, cfg.SensorToken, cfg.PrivacyKey = drillSecret(), drillSecret(), drillSecret()
	t.Setenv("TRAP_AIDECOY_GATEWAY", "")
	hub, err := control.New(ctx, cfg)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	l := wizardPort(t)
	addr := l.Addr().String()
	l.Close()
	f.origin = "https://" + addr
	done := make(chan error, 1)
	go func() { done <- hub.Serve(ctx, addr) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(10 * time.Second):
			t.Error("TLS hub did not stop")
		}
		if err := hub.Close(); err != nil {
			t.Error(err)
		}
	})
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(f.ca)
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		conn, err := tls.DialWithDialer(&net.Dialer{Timeout: time.Second}, "tcp", addr, &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12})
		if err == nil {
			conn.Close()
			return hub
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("local TLS hub did not start")
	return nil
}

func (f *adminFixture) command(op string, flags ...string) []string {
	args := []string{"fleet", op, "--origin", f.origin, "--ca-file", f.caFile, "--token-file", f.tokenFile}
	if op == "prepare" {
		args = append(args, "--plan", f.planFile, "--output", f.dir)
	} else {
		args = append(args, "--directory", f.dir)
	}
	return append(args, flags...)
}

func (f *adminFixture) run(t *testing.T, ok bool, op string, flags ...string) string {
	t.Helper()
	var out, stderr bytes.Buffer
	err := Run(t.Context(), f.command(op, flags...), &out, &stderr)
	raw := out.String() + stderr.String()
	if err != nil {
		raw += err.Error()
	}
	for _, secret := range []string{f.token, f.identities[0], f.input.Nodes[0].Label, f.input.Nodes[0].Recipient, "ticket", "bundle", "BEGIN CERTIFICATE"} {
		if strings.Contains(raw, secret) {
			t.Fatal("private fields in CLI output")
		}
	}
	if (err == nil) != ok || !ok && out.Len() != 0 {
		t.Fatalf("%s wanted success=%v got error=%v", op, ok, err)
	}
	return out.String()
}

func TestFleetAdminLocalTLS(t *testing.T) {
	f := newAdminFixture(t)
	hub := f.start(t)
	digest := strings.TrimSuffix(f.run(t, true, "prepare"), "\n")
	raw, err := readUpdateFile(filepath.Join(f.dir, fleetAdminManifest), fleet.MaxBatchBytes)
	if err != nil || len(digest) != 64 || fleet.SHA256(raw) != digest || bytes.Contains(raw, []byte(f.token)) {
		t.Fatal("bad batch digest or token disclosure")
	}
	batch, err := f.load()
	if err != nil {
		t.Fatal(err)
	}
	for i, n := range batch.Nodes {
		sealed, err := readUpdateFile(filepath.Join(f.dir, fleetDeliveryFile(n.ID)), fleet.MaxBundleBytes)
		if err != nil {
			t.Fatal(err)
		}
		d, err := fleet.Open(sealed, f.identities[i], n.SHA256, n.ID, f.origin, time.Now())
		if err != nil || d.BatchID != batch.BatchID || !bytes.Equal(d.CA, f.ca) || bytes.Contains(raw, []byte(d.SensorToken)) {
			t.Fatal("device delivery does not match")
		}
	}
	check := func(op, state string, flags ...string) fleet.Status {
		t.Helper()
		var s fleet.Status
		if json.Unmarshal([]byte(f.run(t, true, op, flags...)), &s) != nil || !validFleetStatus(batch, s) || s.State != state {
			t.Fatal("unexpected status", s.State)
		}
		return s
	}
	check("status", "prepared")
	f.run(t, false, "prepare")
	f.run(t, false, "activate", "--confirm-sha256", strings.Repeat("0", 64))
	check("status", "prepared")
	// Simulate losing the local activation receipt, then reconcile by status.
	if err := Run(t.Context(), f.command("activate", "--confirm-sha256", digest), fleetBrokenWriter{}, io.Discard); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal(err)
	}
	check("status", "active")
	check("activate", "active", "--confirm-sha256", digest)
	// Query the real control listener's process counters without opening
	// another connection that would affect the sampled totals.
	diag := httptest.NewRequest("GET", "/api/v1/health", nil)
	diag.Header.Set("Authorization", "Bearer "+f.token)
	w := httptest.NewRecorder()
	hub.Handler.ServeHTTP(w, diag)
	var health struct {
		Readings struct {
			Control []struct{ TLS12, TLS13 uint64 } `json:"control_traffic"`
		} `json:"readings"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &health) != nil || len(health.Readings.Control) != 1 ||
		health.Readings.Control[0].TLS12+health.Readings.Control[0].TLS13 < 3 {
		t.Fatal("TLS listener readings missing")
	}
	n := batch.Nodes[0]
	ports := wizardSite(t)
	device := filepath.Join(f.root, "device")
	common := []string{"--node", device, "--key", filepath.Join(f.root, n.ID+".key")}
	install := []string{"fleet", "install", "--bundle", filepath.Join(f.dir, fleetDeliveryFile(n.ID)), "--id", n.ID,
		"--origin", f.origin, "--sha256", n.SHA256, "--http-port", strconv.Itoa(ports.HTTP), "--ssh-port", strconv.Itoa(ports.SSH)}
	for _, args := range [][]string{install, {"fleet", "doctor"}} {
		var out bytes.Buffer
		var receipt fleetDeviceReport
		if err := Run(t.Context(), append(args, common...), &out, io.Discard); err != nil ||
			json.Unmarshal(out.Bytes(), &receipt) != nil || receipt.ID != n.ID || receipt.Batch != batch.BatchID ||
			receipt.Digest != n.SHA256 || receipt.Origin != f.origin || receipt.CASHA256 != batch.CASHA256 ||
			receipt.Online || bytes.Contains(out.Bytes(), []byte(f.token)) {
			t.Fatal("device install/doctor integration", err)
		}
	}
	var nodes, activations int
	if err := hub.Store.DB.QueryRow("SELECT (SELECT count(*) FROM nodes),(SELECT count(*) FROM audit WHERE action='fleet_activated')").Scan(&nodes, &activations); err != nil || nodes != 2 || activations != 1 {
		t.Fatal("unexpected registration count")
	}
	for i, n := range batch.Nodes {
		d, err := fleet.Open(n.Bundle, f.identities[i], n.SHA256, n.ID, f.origin, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		match, ok, err := hub.Registry.Authenticate(t.Context(), d.SensorToken)
		if err != nil || !ok || match.ID != n.ID || match.EvidenceKey != d.EvidenceKey {
			t.Fatal("registration not available")
		}
		if _, err := hub.Registry.Credential(t.Context(), n.ID, 1, i == 0); err != nil {
			t.Fatal(err)
		}
	}
	s := check("status", "conflict")
	if s.Nodes[0].State != "changed" || s.Nodes[1].State != "revoked" {
		t.Fatal("registration changes not reflected")
	}
	f.run(t, false, "activate", "--confirm-sha256", digest)
}

type fleetBrokenWriter struct{}

func (fleetBrokenWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestFleetAdminTransport(t *testing.T) {
	f := newAdminFixture(t)
	var hits atomic.Int32
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/fleet/prepare" || r.Header.Get("Authorization") != "Bearer "+f.token {
			t.Error("unexpected request or redirect")
		}
		w.Header().Set("Content-Type", "application/json")
		switch hits.Add(1) {
		case 1:
			w.Header().Set("Location", "/other")
			w.WriteHeader(307)
		case 2:
			w.WriteHeader(503)
			_, _ = io.WriteString(w, f.token)
		case 3:
			w.WriteHeader(201)
			_, _ = io.WriteString(w, strings.Repeat(" ", fleet.MaxBatchBytes+2))
		case 4:
			w.WriteHeader(201)
			_, _ = io.WriteString(w, `{"batch_id":"ignored","batch_id":"other"}`)
		}
	}))
	pair, err := tls.LoadX509KeyPair(f.certFile, f.keyFile)
	if err != nil {
		t.Fatal(err)
	}
	s.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
	s.StartTLS()
	defer s.Close()
	f.origin = s.URL
	for i := 1; i <= 4; i++ {
		f.run(t, false, "prepare")
		if hits.Load() != int32(i) {
			t.Fatal("followed a redirect or retried a POST")
		}
	}
	other, _ := testutil.FleetTLS(t, time.Now())
	f.caFile = f.put(t, "other.pem", other)
	f.run(t, false, "prepare")
	if hits.Load() != 4 {
		t.Fatal("untrusted TLS origin received the request")
	}
	if _, err := os.Lstat(f.dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unexpected batch output")
	}
}

func TestFleetAdminPrivateAndStrictInputs(t *testing.T) {
	f := newAdminFixture(t)
	parent := filepath.Join(f.root, "publish-parent")
	prior := filepath.Join(f.root, "publish-prior")
	if err := privatefile.Mkdir(parent); err != nil {
		t.Fatal(err)
	}
	output, err := pinFleetOutput(filepath.Join(parent, "batch"))
	if err != nil || os.Rename(parent, prior) != nil || privatefile.Mkdir(parent) != nil {
		t.Fatal("cannot prepare a synthetic output directory replacement")
	}
	if _, err := output.mkdir(t.Context()); !errors.Is(err, errFleetAdminPath) {
		t.Fatal("changed batch destination accepted", err)
	}
	for _, path := range []string{output.path, filepath.Join(prior, "batch")} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("batch created after output parent replacement")
		}
	}
	guard := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("local input error should be caught before POST") }))
	defer guard.Close()
	f.origin = guard.URL
	base, err := readUpdateFile(f.planFile, 96<<10)
	if err != nil {
		t.Fatal(err)
	}
	plan := string(base)
	x := *f
	for i, raw := range []string{
		strings.Replace(plan, `"minutes": 30`, `"minutes": 4`, 1),
		strings.Replace(plan, `"minutes": 30`, `"minutes": 1441`, 1),
		strings.Replace(plan, `"minutes": 30`, `"minutes": 10, "minutes": 30`, 1),
		strings.Replace(plan, `"minutes": 30`, `"Minutes": 30`, 1),
		strings.Replace(plan, `"minutes": 30`, `"minutes": 30, "origin": "https://127.0.0.1"`, 1),
		strings.Replace(plan, `"minutes": 30`, `"minutes": 30, "ca": null`, 1),
		strings.Replace(plan, `"recipient"`, `"Recipient"`, 1),
		strings.Replace(plan, f.input.Nodes[0].Recipient, f.input.Nodes[1].Recipient, 1),
		strings.Replace(plan, "station-a", "station-b", 1),
		plan + "{}",
	} {
		x.planFile = f.put(t, "invalid-"+strconv.Itoa(i)+".json", []byte(raw))
		if _, err := x.plan(); !errors.Is(err, fleet.ErrPlan) {
			t.Fatalf("accepted invalid plan %d", i)
		}
	}
	x.planFile = f.planFile
	if _, err := x.plan(); err != nil {
		t.Fatal(err)
	}
	near, _ := testutil.FleetTLS(t, time.Now().Add(-48*time.Hour+20*time.Minute))
	x.ca = near
	if _, err := x.plan(); !errors.Is(err, fleet.ErrPlan) {
		t.Fatal("CA expires before delivery deadline")
	}
	f.run(t, false, "prepare", "--origin", f.origin)
	f.run(t, false, "prepare", "--"+f.token)
	for _, origin := range []string{"http://127.0.0.1", "https://127.0.0.1/", "https://127.0.0.1:0", "https://127.0.0.1?query"} {
		x := *f
		x.origin = origin
		x.run(t, false, "prepare")
	}
	for i, secret := range []string{"short", f.token + "\n\n", f.token + " ", f.token + "\x00", f.token + "\r", strings.Repeat("a", 506)} {
		x := *f
		x.tokenFile = f.put(t, "bad-"+strconv.Itoa(i)+".token", []byte(secret))
		if err := Run(t.Context(), x.command("prepare"), io.Discard, io.Discard); !errors.Is(err, errFleetAdminToken) {
			t.Fatal("invalid token", i, err)
		}
	}
	f.put(t, "site.json", []byte("{}"))
	if err := Run(t.Context(), f.command("prepare"), io.Discard, io.Discard); !errors.Is(err, errFleetAdminPath) {
		t.Fatal("managed site should be refused", err)
	}
}

func TestFleetAdminTwentyNodeBatch(t *testing.T) {
	f := newAdminFixture(t)
	hub := f.start(t)
	for len(f.input.Nodes) < fleet.MaxNodes {
		_, recipient, err := fleet.GenerateKey()
		if err != nil {
			t.Fatal(err)
		}
		id := "node-" + strconv.Itoa(len(f.input.Nodes)+1)
		f.input.Nodes = append(f.input.Nodes, fleet.Target{ID: id, Label: id, Recipient: recipient})
	}
	data, err := json.Marshal(f.input)
	if err != nil {
		t.Fatal(err)
	}
	f.planFile = f.put(t, "fleet-20.json", data)
	digest := strings.TrimSpace(f.run(t, true, "prepare"))
	b, err := f.load()
	if err != nil || len(b.Nodes) != fleet.MaxNodes || b.Digest() != digest {
		t.Fatal("incomplete delivery", err)
	}
	for i, n := range b.Nodes {
		if n.Target != f.input.Nodes[i] {
			t.Fatalf("delivery %d reordered", i)
		}
	}
	f.run(t, true, "activate", "--confirm-sha256", digest)
	var nodes int
	if err := hub.Store.DB.QueryRow("SELECT count(*) FROM nodes").Scan(&nodes); err != nil || nodes != fleet.MaxNodes {
		t.Fatal("incorrect registration count", err)
	}
	// Existing IDs and a full registry cannot be replaced by a second plan.
	f.dir = filepath.Join(f.root, "another-batch")
	f.run(t, false, "prepare")
	if _, err := os.Stat(f.dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unexpected directory after rejected preparation")
	}
}

func TestFleetAdminValidateBeforeActivate(t *testing.T) {
	f := newAdminFixture(t)
	hub := f.start(t)
	digest := strings.TrimSpace(f.run(t, true, "prepare"))
	batch, err := f.load()
	if err != nil {
		t.Fatal(err)
	}
	other := f.fleetAdmin
	other.origin += "0"
	if _, err := other.load(); err == nil {
		t.Fatal("accepted different origin")
	}
	other = f.fleetAdmin
	other.ca = append(bytes.Clone(f.ca), '\n')
	if _, err := other.load(); err == nil {
		t.Fatal("accepted changed root PEM")
	}
	status := fleet.Status{BatchID: batch.BatchID, Created: batch.Created, Expires: batch.Expires, Digest: digest, State: "active"}
	for _, n := range batch.Nodes {
		status.Nodes = append(status.Nodes, fleet.NodeStatus{ID: n.ID, State: "active", Version: 1})
	}
	if !validFleetStatus(batch, status) {
		t.Fatal("valid registration rejected")
	}
	for i, change := range []func(*fleet.Status){
		func(s *fleet.Status) { s.BatchID = "other" },
		func(s *fleet.Status) { s.Digest = "other" },
		func(s *fleet.Status) { s.Expires++ },
		func(s *fleet.Status) { s.Nodes = s.Nodes[:1] },
		func(s *fleet.Status) { s.Nodes[0], s.Nodes[1] = s.Nodes[1], s.Nodes[0] },
		func(s *fleet.Status) { s.Nodes[0].State = "changed" },
		func(s *fleet.Status) { s.Nodes[0].Version = 2 },
		func(s *fleet.Status) { s.State = "prepared" },
		func(s *fleet.Status) { s.State = "unknown" },
	} {
		s := status
		s.Nodes = append([]fleet.NodeStatus(nil), status.Nodes...)
		change(&s)
		if validFleetStatus(batch, s) {
			t.Fatal("accepted mismatched status", i)
		}
	}
	activate := func() {
		t.Helper()
		if err := Run(t.Context(), f.command("activate", "--confirm-sha256", digest), io.Discard, io.Discard); !errors.Is(err, fleet.ErrBatch) {
			t.Fatal("inconsistent batch reached activation", err)
		}
	}
	manifest := filepath.Join(f.dir, fleetAdminManifest)
	raw, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifest, append(raw, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	activate()
	if err := os.WriteFile(manifest, raw, 0600); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(f.dir, fleetDeliveryFile(batch.Nodes[0].ID))
	if err := os.WriteFile(name, batch.Nodes[1].Bundle, 0600); err != nil {
		t.Fatal(err)
	}
	activate()
	if err := os.WriteFile(name, batch.Nodes[0].Bundle, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.load(); err != nil {
		t.Fatal(err)
	}
	if err := privatefile.WriteExclusive(filepath.Join(f.dir, "extra.age"), []byte("unrelated")); err != nil {
		t.Fatal(err)
	}
	activate()
	var count int
	if err := hub.Store.DB.QueryRow("SELECT count(*) FROM nodes").Scan(&count); err != nil || count != 0 {
		t.Fatal("unexpected registration")
	}
}
