package regional

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/google/uuid"
)

// The parent provisions the isolated database and sends only the synthetic
// binding and exercise identity through an inherited pipe. The HTTP API
// cannot change its own writer grant, select a database or arm an exit.
type processAPIConfig struct {
	Backend               Backend
	File, Instance, Nonce string
	Writer                Writer
}
type processAPIReady struct {
	PID         int
	Address     string
	Certificate []byte
}

func runProcessAPI(t *testing.T) {
	in := bufio.NewScanner(os.Stdin)
	scope, sample := syntheticCommit()
	var cfg processAPIConfig
	if !in.Scan() || json.Unmarshal(in.Bytes(), &cfg) != nil || !validID(cfg.Instance) || !validID(cfg.Nonce) ||
		cfg.Writer.Scope != scope || cfg.Writer != (Writer{scope, ownerA, 1}) && cfg.Writer != (Writer{scope, ownerB, 2}) ||
		cfg.Backend == SQLite && filepath.Base(cfg.File) != "process-api.db" {
		t.Fatal("invalid synthetic process input")
	}
	db := apiDB(t, cfg.Backend, cfg.File)
	db.SetMaxOpenConns(8)
	root, err := Open(t.Context(), db, cfg.Backend)
	if err != nil {
		t.Fatal("open isolated store")
	}
	allow := func(r *http.Request, s enterprise.EventScope, _ string) bool {
		peer, err := netip.ParseAddrPort(r.RemoteAddr)
		return err == nil && peer.Addr().IsLoopback() && s == scope && r.TLS != nil && r.Header.Get("X-Lab-Scope") == cfg.Nonce
	}
	decide := func(_ context.Context, c Control, e enterprise.EventInput) (Commit, error) {
		if c.Writer != cfg.Writer {
			return Commit{}, ErrFenced
		}
		next := sample
		if e.Observation.EventID != sample.Input.Observation.EventID {
			next.Case = nil
		}
		return next, nil
	}
	api, err := NewReplica(boundLedger(t, root, cfg.Writer), cfg.Instance, allow, decide)
	if err != nil {
		t.Fatal(err)
	}
	var interrupt, watch atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if watch.Load() && r.Method == http.MethodPost && r.URL.Path == "/observations" &&
			allow(r, scope, "") && watch.CompareAndSwap(true, false) {
			fmt.Println("entered")
		}
		if r.Method == http.MethodPost && r.URL.Path == "/observations" && allow(r, scope, "") && interrupt.CompareAndSwap(true, false) {
			// Commit through the real Replica. Withhold the response and
			// crash only after the handler has returned a fresh sequence.
			sink := httptest.NewRecorder()
			api.ServeHTTP(sink, r)
			var receipt Result
			if sink.Code == http.StatusOK && json.Unmarshal(sink.Body.Bytes(), &receipt) == nil && receipt.Sequence == 2 && !receipt.Replayed {
				os.Exit(44)
			}
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		api.ServeHTTP(w, r)
	}))
	defer server.Close()
	address := server.Listener.Addr().String()
	addr, err := netip.ParseAddrPort(address)
	if err != nil || !addr.Addr().IsLoopback() || json.NewEncoder(os.Stdout).Encode(processAPIReady{os.Getpid(), address, server.Certificate().Raw}) != nil {
		t.Fatal("invalid local listener")
	}
	for in.Scan() {
		switch in.Text() {
		case "withhold":
			interrupt.Store(true)
			fmt.Println("armed")
		case "watch":
			watch.Store(true)
			fmt.Println("watching")
		case "stop":
			return
		default:
			t.Fatal("unknown barrier")
		}
	}
	if in.Err() != nil {
		t.Fatal("lost parent")
	}
}

type processAPI struct {
	cfg    processAPIConfig
	cmd    *exec.Cmd
	input  io.WriteCloser
	output *bufio.Reader
	url    string
	client *http.Client
}
type processResponse struct {
	status int
	replay bool
	body   []byte
	err    error
}

func processLabEnv(b Backend) []string {
	var env []string
	for _, name := range []string{"SystemRoot", "PATH", "TMPDIR", "TEMP", "TMP", "SAHARA_TEST_PG_PORT", "SAHARA_TEST_PG_PASSWORD"} {
		if b != Postgres && strings.HasPrefix(name, "SAHARA_TEST_PG_") {
			continue
		}
		if value, found := os.LookupEnv(name); found {
			env = append(env, name+"="+value)
		}
	}
	return env
}

func startProcessAPI(t *testing.T, ctx context.Context, b Backend, path string, w Writer) *processAPI {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestRegionalProcessAPI$", "-test.timeout=50s")
	cmd.Env = append(processLabEnv(b), "SAHARA_REGIONAL_TEST_API=1")
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	p := &processAPI{cfg: processAPIConfig{b, path, uuid.NewString(), uuid.NewString(), w}, cmd: cmd, input: input, output: bufio.NewReader(output)}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		input.Close()
		if p.client != nil {
			p.client.CloseIdleConnections()
		}
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	if json.NewEncoder(input).Encode(p.cfg) != nil {
		t.Fatal("process init")
	}
	line, err := p.output.ReadBytes('\n')
	var ready processAPIReady
	if err != nil || json.Unmarshal(line, &ready) != nil || ready.PID != cmd.Process.Pid {
		t.Fatal("child handshake failed")
	}
	addr, err := netip.ParseAddrPort(ready.Address)
	if err != nil || !addr.Addr().IsLoopback() || addr.Port() == 0 {
		t.Fatal("not loopback")
	}
	cert, err := x509.ParseCertificate(ready.Certificate)
	if err != nil {
		t.Fatal("invalid server certificate")
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	p.url = "https://" + addr.String()
	p.client = &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}}}
	return p
}

func (p *processAPI) stop(t *testing.T) {
	t.Helper()
	if _, err := fmt.Fprintln(p.input, "stop"); err != nil {
		t.Fatal(err)
	}
	if err := p.cmd.Wait(); err != nil {
		t.Fatal("service did not stop cleanly", err)
	}
}

func (p *processAPI) call(ctx context.Context, route string, value any, allowed bool) processResponse {
	method := http.MethodGet
	var data []byte
	if value != nil {
		method = http.MethodPost
		var err error
		data, err = json.Marshal(value)
		if err != nil {
			return processResponse{err: err}
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, p.url+route, bytes.NewReader(data))
	if err != nil {
		return processResponse{err: err}
	}
	if allowed {
		req.Header.Set("X-Lab-Scope", p.cfg.Nonce)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return processResponse{err: err}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return processResponse{resp.StatusCode, resp.Header.Get("X-Sahara-Replay") == "true", body, err}
}

func (p *processAPI) expect(t *testing.T, ctx context.Context, route string, value any, status int) processResponse {
	t.Helper()
	r := p.call(ctx, route, value, true)
	if r.err != nil || r.status != status || status != 200 && len(r.body) != 0 {
		t.Fatalf("%s returned %d want %d err=%v", route, r.status, status, r.err)
	}
	return r
}

func (p *processAPI) metrics(t *testing.T, ctx context.Context) Metrics {
	t.Helper()
	var m Metrics
	if json.Unmarshal(p.expect(t, ctx, "/metrics", nil, 200).body, &m) != nil || m.Instance != p.cfg.Instance {
		t.Fatal("wrong API identity")
	}
	return m
}

// Exercise independently started API processes with distinct pools. Before
// handoff the replicas share one logical writer. Afterwards only the new
// grant is effective, even if an old instance remains up.
func processAPIContract(t *testing.T, b Backend) {
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "process-api.db")
	root, err := Open(ctx, apiDB(t, b, path), b)
	if err != nil {
		t.Fatal(err)
	}
	s, in := syntheticCommit()
	cfg, err := root.Enroll(ctx, s, ownerA, uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	owner := boundLedger(t, root, cfg.Writer)
	first := startProcessAPI(t, ctx, b, path, cfg.Writer)
	peer := startProcessAPI(t, ctx, b, path, cfg.Writer)
	if first.cmd.Process.Pid == peer.cmd.Process.Pid || first.url == peer.url || first.cfg.Instance == peer.cfg.Instance {
		t.Fatal("shared process or listener")
	}
	for _, p := range []*processAPI{first, peer} {
		if r := p.call(ctx, "/state", nil, false); r.err != nil || r.status != 403 || len(r.body) != 0 {
			t.Fatal("unauthorized read")
		}
	}
	trial := Change{Operation: uuid.NewString(), Action: "trial", Expected: 1, Digest: strings.Repeat("c", 64)}
	start := time.Now()
	for _, batch := range []struct {
		route string
		value any
	}{{"/changes", trial}, {"/observations", in.Input}} {
		ready := make(chan struct{})
		results := make(chan processResponse, 24)
		var group sync.WaitGroup
		for i := range 24 {
			p := []*processAPI{first, peer}[i%2]
			group.Go(func() { <-ready; results <- p.call(ctx, batch.route, batch.value, true) })
		}
		close(ready)
		group.Wait()
		close(results)
		writes := 0
		for r := range results {
			if r.err != nil || r.status != 200 {
				t.Fatal(batch.route, r.status, r.err)
			}
			if !r.replay {
				writes++
			}
			if batch.route == "/observations" {
				var ack Result
				if json.Unmarshal(r.body, &ack) != nil || ack.Sequence != 1 || ack.Replayed != r.replay || ack.Reply != in.Reply {
					t.Fatal("different receipt")
				}
			} else {
				var c Control
				if json.Unmarshal(r.body, &c) != nil || c.Writer != cfg.Writer || c.Revision != 2 || c.Trial != trial.Digest {
					t.Fatal("different edit")
				}
			}
		}
		if writes != 1 {
			t.Fatal("non-idempotent write", writes)
		}
	}
	x, y := first.metrics(t, ctx), peer.metrics(t, ctx)
	if x.Commits+y.Commits != 2 || x.Replays+y.Replays != 46 || x.Refused != 1 || y.Refused != 1 {
		t.Fatal("inconsistent totals", x, y)
	}
	if !bytes.Equal(first.expect(t, ctx, "/state", nil, 200).body, peer.expect(t, ctx, "/state", nil, 200).body) {
		t.Fatal("disagreeing state")
	}
	t.Logf("separate_api_processes=2 loopback_tls=true submissions=48 commits=2 replays=46 elapsed_ms=%d", time.Since(start).Milliseconds())
	lease, err := owner.Acquire(ctx, s, uuid.NewString(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err = owner.Apply(ctx, lease, 1); err != nil {
		t.Fatal(err)
	}
	second := in.Input
	second.Observation.EventID[15] = 2
	if _, err = fmt.Fprintln(first.input, "withhold"); err != nil {
		t.Fatal(err)
	}
	if reply, err := first.output.ReadString('\n'); err != nil || strings.TrimSpace(reply) != "armed" {
		t.Fatal("missing crash barrier")
	}
	if r := first.call(ctx, "/observations", second, true); r.err == nil || ctx.Err() != nil {
		t.Fatal("no lost response", r.status)
	}
	var stopped *exec.ExitError
	if !errors.As(first.cmd.Wait(), &stopped) || stopped.ExitCode() != 44 {
		t.Fatal("wrong child exit")
	}
	started := time.Now()
	expectReplay := func(p *processAPI) {
		r := p.expect(t, ctx, "/observations", second, 200)
		var ack Result
		if !r.replay || json.Unmarshal(r.body, &ack) != nil || !ack.Replayed || ack.Sequence != 2 || ack.Reply != in.Reply {
			t.Fatal("unconfirmed second event")
		}
	}
	expectReplay(peer)
	conflict := second
	conflict.Observation.Method = "HEAD"
	peer.expect(t, ctx, "/observations", conflict, 409)
	cut, err := owner.Snapshot(ctx, s)
	if err != nil || cut.Position != 1 || cut.Summary.Events != 2 || cut.Summary.Pending != 1 || cut.Summary.CaseRevisions != 1 {
		t.Fatal("lost commit", err)
	}
	granted := Writer{s, ownerB, 2}
	next := startProcessAPI(t, ctx, b, path, granted)
	next.expect(t, ctx, "/state", nil, 409)
	third := in.Input
	third.Observation.EventID[15] = 3
	next.expect(t, ctx, "/observations", third, 409)
	frozen, err := owner.Freeze(ctx, cut, ownerB, uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []*processAPI{peer, next} {
		p.expect(t, ctx, "/observations", third, 409)
	}
	activation, err := root.Activate(ctx, frozen, ownerB, uuid.NewString(), uuid.NewString())
	if err != nil || activation.Control.Writer != granted || activation.Control.Revision != 4 {
		t.Fatal("failed handoff", err)
	}
	if err = owner.Apply(ctx, lease, 2); !errors.Is(err, ErrFenced) {
		t.Fatal("previous worker still active")
	}
	promote := Change{Operation: uuid.NewString(), Action: "promote", Digest: trial.Digest, Expected: 4}
	peer.expect(t, ctx, "/state", nil, 409)
	peer.expect(t, ctx, "/changes", promote, 409)
	peer.expect(t, ctx, "/observations", third, 409)
	expectReplay(next)
	if next.expect(t, ctx, "/changes", promote, 200).replay {
		t.Fatal("unexpected promote replay")
	}
	var receipt Result
	r := next.expect(t, ctx, "/observations", third, 200)
	if r.replay || json.Unmarshal(r.body, &receipt) != nil || receipt.Sequence != 3 || receipt.Replayed || receipt.Reply != in.Reply {
		t.Fatal("new writer did not advance once")
	}
	peer.expect(t, ctx, "/observations", third, 409)
	if m := peer.metrics(t, ctx); m.Commits != y.Commits || m.Refused != y.Refused+6 {
		t.Fatal("old instance totals", m)
	}
	if m := next.metrics(t, ctx); m.Commits != 2 || m.Replays != 1 || m.Refused != 3 {
		t.Fatal("new instance totals", m)
	}
	current := boundLedger(t, root, granted)
	token, err := current.Acquire(ctx, s, uuid.NewString(), time.Minute)
	if err != nil || token.Position != 1 || token.Epoch <= lease.Epoch {
		t.Fatal("continuity", err)
	}
	for _, seq := range []int64{2, 3} {
		if err = current.Apply(ctx, token, seq); err != nil {
			t.Fatal(err)
		}
	}
	final, err := current.Snapshot(ctx, s)
	if err != nil || final.Control.Revision != 5 || final.Control.Plan != trial.Digest || final.Position != 3 ||
		final.Summary.Events != 3 || final.Summary.CaseRevisions != 1 || final.Summary.Pending != 0 {
		t.Fatal("different durable outcome", err)
	}
	t.Logf("lost_response_exit=44 surviving_replay=2 changed_payload=409 term=2 old_api=409 checkpoint=3 pending=0 handoff_including_startup_ms=%d", time.Since(started).Milliseconds())
	peer.stop(t)
	next.stop(t)
}

func TestRegionalProcessAPI(t *testing.T) {
	if os.Getenv("SAHARA_REGIONAL_TEST_API") == "1" {
		runProcessAPI(t)
		return
	}
	t.Run("SQLite", func(t *testing.T) { processAPIContract(t, SQLite) })
	t.Run("PostgreSQL", func(t *testing.T) { processAPIContract(t, Postgres) })
}
