package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/siem"
	"github.com/Coff0xc/sahara/internal/siemexport"
	"github.com/google/uuid"
)

func TestSIEMDeliveryThroughControl(t *testing.T) {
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
	server := httptest.NewServer(hub.Handler)
	defer server.Close()
	node, err := site.roleConfig(root, "sensor")
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	auth := filepath.Join(t.TempDir(), "accounts")
	if err := privatefile.Mkdir(auth); err != nil {
		t.Fatal(err)
	}
	token := filepath.Join(auth, "test.token")
	manage := func(op string, flags ...string) {
		t.Helper()
		args := append([]string{"service-account", op, "--site", root, "--id", "siem-test"}, flags...)
		if err := Run(ctx, args, io.Discard, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	manage("issue", "--role", "siem", "--output", token)
	issue := func() string {
		t.Helper()
		id := uuid.New()
		o := model.Observation{EventID: id, SensorID: node.SensorID, SessionKey: strings.Repeat("c", 64), PeerRef: strings.Repeat("f", 24), Transport: "http", Target: "root", Method: "GET", Respond: true}
		raw, _ := json.Marshal(o)
		req, err := http.NewRequestWithContext(ctx, "POST", server.URL+"/internal/v1/interact", bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+node.SensorToken)
		req.Header.Set("Content-Type", "application/json")
		res, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			t.Fatal(res.StatusCode)
		}
		return id.String()
	}
	dir := filepath.Join(t.TempDir(), "export")
	check := func(ok bool, args ...string) siemexport.Report {
		t.Helper()
		var out, stderr bytes.Buffer
		err := Run(ctx, append([]string{"siem"}, args...), &out, &stderr)
		if (err == nil) != ok || strings.Contains(out.String()+stderr.String(), "sa1.") {
			t.Fatalf("expected success %v: %v %s", ok, err, out.String())
		}
		var r siemexport.Report
		if json.Unmarshal(out.Bytes(), &r) != nil {
			t.Fatal("invalid JSON report")
		}
		return r
	}
	pull := func(ok bool, args ...string) siemexport.Report {
		t.Helper()
		defaults := []string{"pull", "--url", server.URL, "--directory", dir, "--token-file", token, "--rate", "120", "--retries", "0"}
		return check(ok, append(defaults, args...)...)
	}
	if r := pull(true); r.Cursor != 0 || r.Segments != 0 || r.Stream == "" {
		t.Fatal(r)
	}
	first := issue()
	second := issue()
	for _, format := range []string{"elastic", "splunk"} {
		t.Run("control-to-"+format, func(t *testing.T) {
			checkControlReceiver(t, server.URL, token, format, [2]string{first, second})
		})
	}
	if r := pull(false, "--max-bytes", "1"); r.Events != 0 || r.Cursor != 0 {
		t.Fatal(r)
	}
	r := pull(true, "--limit", "1", "--max-pages", "1")
	if r.Cursor != 1 || r.Events != 1 || r.State != "page_limit" {
		t.Fatal(r)
	}
	if r := pull(true); r.Cursor != 2 || r.Events != 2 || r.Segments != 2 || r.State != "caught_up" {
		t.Fatal(r)
	}
	if r := pull(true); r.Cursor != 2 || r.Segments != 2 || r.Duplicates != 0 {
		t.Fatal(r)
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.ndjson"))
	if err != nil || len(files) != 2 {
		t.Fatal(err, len(files))
	}
	for i, file := range files {
		if _, err := privatefile.StatRegular(file); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(file)
		var e siem.Event
		if err != nil || json.Unmarshal(data, &e) != nil || !siem.ValidExternal(e) ||
			e.Event.ID != []string{first, second}[i] || !bytes.HasSuffix(data, []byte("\n")) ||
			bytes.Contains(data, []byte(strings.Repeat("f", 24))) || bytes.Contains(data, []byte("sa1.")) {
			t.Fatal("bad segment", i, err)
		}
	}
	// The Wazuh branch reads the verified ECS files, never the control API.
	wazuhDir := filepath.Join(t.TempDir(), "collector")
	for _, op := range []string{"wazuh", "wazuh-status", "wazuh"} {
		var out bytes.Buffer
		if err := Run(ctx, []string{"siem", op, "--site", root, "--directory", dir, "--output", wazuhDir}, &out, io.Discard); err != nil {
			t.Fatal(op, err)
		}
		var status siemexport.WazuhReport
		if json.Unmarshal(out.Bytes(), &status) != nil || status.State != "current" || status.Events != 2 || status.Files != 1 || status.Confirmation != "local_files_only" {
			t.Fatal(op, out.String())
		}
	}
	wazuhRaw, err := os.ReadFile(filepath.Join(wazuhDir, "sahara-00000001.jsonl"))
	if err != nil || bytes.Count(wazuhRaw, []byte("\n")) != 2 || bytes.Contains(wazuhRaw, []byte(first)) || bytes.Contains(wazuhRaw, []byte(second)) || bytes.Contains(wazuhRaw, []byte("sa1.")) {
		t.Fatal("unexpected Wazuh output", err)
	}
	periodic, stop := context.WithCancel(ctx)
	defer stop()
	nextDir := filepath.Join(t.TempDir(), "next-collector")
	once := &opsStopWriter{stop: stop}
	if err := Run(periodic, []string{"siem", "wazuh", "--state-dir", filepath.Join(root, "control"), "--directory", dir,
		"--output", nextDir, "--continue-from", wazuhDir, "--interval", "5s"}, once, io.Discard); err != nil {
		t.Fatal(err)
	}
	var resumed siemexport.WazuhReport
	if json.Unmarshal(once.Bytes(), &resumed) != nil || resumed.PriorEvents != 2 || resumed.Events != 0 || resumed.State != "current" {
		t.Fatal("incorrect handover or extra interval", once.String())
	}
	bad := filepath.Join(root, "unexpected-wazuh")
	if err := Run(ctx, []string{"siem", "wazuh", "--site", root, "--directory", dir, "--output", bad}, io.Discard, io.Discard); err == nil {
		t.Fatal("Wazuh output must remain outside site")
	}
	if _, err := os.Stat(bad); !os.IsNotExist(err) {
		t.Fatal("created output inside site")
	}
	// The same directory must reject a new output shape or a new origin.
	pull(false, "--format", "splunk")
	if got := check(false, "pull", "--url", "http://127.0.0.1:1", "--directory", dir,
		"--token-file", token, "--rate", "120", "--retries", "0"); got.Requests != 0 || got.State != "error" {
		t.Fatal("changed origin reached the receiver", got)
	}
	if got := check(true, "status", "--directory", dir); got.Cursor != 2 {
		t.Fatal("changed origin changed the local cursor", got)
	}
	if err := hub.Store.RenewSIEMStream(ctx); err != nil {
		t.Fatal(err)
	}
	issue()
	changed := pull(false)
	if changed.State != "stream_change" || changed.Cursor != 2 || changed.ProposedStream == "" || changed.Stream != r.Stream {
		t.Fatal(changed)
	}
	if got := pull(false, "--accept-stream", uuid.NewString()); got.State != "stream_change" {
		t.Fatal(got)
	}
	if got := pull(true, "--accept-stream", changed.ProposedStream); got.StreamChanges != 1 ||
		got.Events != 3 || got.Duplicates != 2 || got.Segments != 3 || got.Cursor != 3 {
		t.Fatal(got)
	}
	lost := issue()
	if _, err := hub.Store.DB.ExecContext(ctx, "DELETE FROM events WHERE id=?", lost); err != nil {
		t.Fatal(err)
	}
	deny := pull(false)
	if deny.State != "gap" || deny.Cursor != 3 || deny.ProposedGap == nil || deny.ProposedGap.Unavailable != 1 || deny.GapApproval == "" {
		t.Fatal(deny)
	}
	if got := pull(false, "--accept-gap", strings.Repeat("a", 64)); got.Cursor != 3 || got.GapApproval != deny.GapApproval {
		t.Fatal(got)
	}
	approved := pull(true, "--accept-gap", deny.GapApproval)
	if approved.Segments != 3 || approved.Events != 3 || approved.Cursor != 4 || approved.Missing != 1 ||
		approved.LastGap == nil || len(approved.LastGap.Ranges) != 1 || approved.LastGap.Ranges[0].From != 4 {
		t.Fatal(approved)
	}
	manage("revoke")
	if got := pull(false); got.Requests != 1 || got.Cursor != 4 {
		t.Fatal(got)
	}
	server.Close()
	if got := check(true, "status", "--directory", dir); got.State != "verified_local" || got.LastGap == nil || got.Cursor != 4 {
		t.Fatal(got)
	}
	if err := os.WriteFile(files[0], []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	check(false, "status", "--directory", dir)
	if got := pull(false); got.Requests != 0 {
		t.Fatal("fetched before integrity verification")
	}
}

func TestSIEMCLIRejectsCredentialArgument(t *testing.T) {
	var out bytes.Buffer
	bad := "sa1.invalid.fixture"
	err := runSIEM(context.Background(), []string{"pull", "--" + bad}, &out, &out)
	if err == nil || strings.Contains(err.Error()+out.String(), bad) {
		t.Fatal("unsafe flag parser")
	}
	dir := filepath.Join(t.TempDir(), "missing")
	for _, args := range [][]string{
		{"pull", "--directory", dir, "--directory=" + dir},
		{"status", "--directory", dir, "--directory", dir},
		{"deliver", "--directory", dir, "--directory", dir},
		{"deliver", "--directory", dir, "--review-id=", "--decision="},
		{"deliver", "--directory", dir, "--review-id", "11111111-1111-4111-8111-111111111111", "--decision", "retry", "--url="},
		{"delivery-status", "--directory", dir, "--directory", dir},
		{"wazuh-status", "--state-dir", dir, "--state-dir", dir, "--directory", dir, "--output", dir},
	} {
		out.Reset()
		err = runSIEM(t.Context(), args, &out, &out)
		if err == nil || out.Len() != 0 {
			t.Fatal("ambiguous input reached SIEM operation", args[0])
		}
	}
	if _, err = os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatal("ambiguous input created an export directory")
	}
	expired, expire := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer expire()
	if err := runSIEM(expired, []string{"wazuh-status", "--state-dir", dir, "--directory", dir, "--output", dir}, &out, &out); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("Wazuh status hid its deadline", err)
	}
}

func TestSIEMExplicitDeliveryCLI(t *testing.T) {
	auth := filepath.Join(t.TempDir(), "private")
	if err := privatefile.Mkdir(auth); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "elastic")
	token := filepath.Join(auth, "source.token")
	key := filepath.Join(auth, "destination.token")
	ca := filepath.Join(auth, "roots.pem")
	service := "sa1.test." + rand.Text() + rand.Text()
	apiKey := base64.StdEncoding.EncodeToString([]byte("synthetic:" + rand.Text()))
	if err := privatefile.WriteExclusive(token, []byte(service)); err != nil {
		t.Fatal(err)
	}
	if err := privatefile.WriteExclusive(key, []byte(apiKey)); err != nil {
		t.Fatal(err)
	}
	id := uuid.NewString()
	e := siem.FromRecord(siem.Record{ID: id, Created: 1780000000, Sequence: 1, Protocol: "http", Action: "root"}, nil, nil)
	stream := uuid.NewString()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+service {
			t.Error("source credential mismatch")
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(siem.Page{SchemaVersion: 1, StreamID: stream, NextCursor: 1, HighWatermark: 1, Events: []siem.Event{e}})
	}))
	defer source.Close()
	var posts atomic.Int32
	receiver := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		posts.Add(1)
		if r.Header.Get("Authorization") != "ApiKey "+apiKey || r.Method != "POST" || r.URL.Path != "/_bulk" {
			t.Error("wrong receiver contract")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"errors":false,"items":[{"index":{"_index":"sahara-events","_id":"`+id+`","status":201,"result":"created"}}]}`)
	}))
	defer receiver.Close()
	if err := privatefile.WriteExclusive(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: receiver.Certificate().Raw})); err != nil {
		t.Fatal(err)
	}
	run := func(verb string, flags ...string) string {
		t.Helper()
		var out bytes.Buffer
		cmd := append([]string{"siem", verb, "--directory", dir}, flags...)
		if err := Run(t.Context(), cmd, &out, io.Discard); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), service) || strings.Contains(out.String(), apiKey) {
			t.Fatal("CLI leaked secret")
		}
		return out.String()
	}
	run("pull", "--url", source.URL, "--token-file", token, "--format", "elastic")
	if !strings.Contains(run("delivery-status"), "not_configured") || posts.Load() != 0 {
		t.Fatal("unrequested delivery")
	}
	output := run("deliver", "--url", receiver.URL, "--credential-file", key, "--ca-file", ca)
	if !strings.Contains(output, `"receiver_confirmed":1`) || !strings.Contains(run("delivery-status"), `"state":"settled"`) || posts.Load() != 1 {
		t.Fatal(output)
	}
}
