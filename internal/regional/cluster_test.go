package regional

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/google/uuid"
)

const ownerA = "ac344ea9-07f8-4379-aa11-0b389d29e21d"
const ownerB = "bc344ea9-07f8-4379-aa11-0b389d29e21d"

func apiDB(t *testing.T, backend Backend, path string) *sql.DB {
	t.Helper()
	if backend == Postgres {
		return postgresDB(t)
	}
	if backend != SQLite || path == "" {
		t.Fatal("backend")
	}
	db, err := sql.Open("sqlite", sqliteURL(path))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func boundLedger(t *testing.T, l *Ledger, w Writer) *Ledger {
	t.Helper()
	r, err := l.WithWriter(w)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func workerOverlap(t *testing.T, mode string) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	backend := Backend(os.Getenv("SAHARA_REPLICA_DB"))
	db := apiDB(t, backend, os.Getenv("SAHARA_REPLICA_FILE"))
	// The parent finished bootstrap before spawning either worker.
	s, _ := syntheticCommit()
	l := boundLedger(t, &Ledger{db: db, backend: backend}, Writer{s, ownerA, 1})
	id := os.Getenv("SAHARA_REPLICA_WID")
	switch mode {
	case "before":
		lease := acquireEventually(t, ctx, l, s, id, 1800*time.Millisecond)
		tx, err := l.begin(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		if err = l.apply(ctx, tx, lease, 1); err != nil {
			t.Fatal(err)
		}
		fmt.Println("uncommitted")
		var permit string
		if _, err = fmt.Scanln(&permit); err != nil || permit != "exit" {
			t.Fatal("barrier")
		}
		os.Exit(41)
	case "after":
		fmt.Println("waiting")
		next := acquireEventually(t, ctx, l, s, id, 1500*time.Millisecond)
		if next.Position != 0 || next.Epoch != 3 {
			t.Fatal("checkpoint advanced before commit")
		}
		if err := l.Apply(ctx, next, 1); err != nil {
			t.Fatal(err)
		}
		os.Exit(42)
	case "rejoin":
		// The previous worker crashed after its receipt was committed.
		// A new process recovers its old identity, without a new lease.
		if err := l.Apply(ctx, Lease{Scope: s, Epoch: 3, Worker: id}, 2); !errors.Is(err, ErrFenced) {
			t.Fatal("restarted worker advanced with a stale lease", err)
		}
		if _, err := l.Acquire(ctx, s, id, time.Second); !errors.Is(err, ErrFenced) {
			t.Fatal("restarted worker displaced active consumer", err)
		}
		fmt.Println("fenced")
	default:
		t.Fatal("bad mode")
	}
}

func runOverlap(t *testing.T, ctx context.Context, l *Ledger, path string, s enterprise.EventScope) Lease {
	t.Helper()
	return runObservedOverlap(t, ctx, l, path, s, nil, nil)
}

// The optional barriers let the mixed exercise prove both HTTP handlers are
// active during the uncommitted transaction and inspect the durable state
// after both exits, before the next worker claims the partition.
func runObservedOverlap(t *testing.T, ctx context.Context, l *Ledger, path string, s enterprise.EventScope, running func(int, int), stopped func()) Lease {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	begin := func(mode, marker, id string) (*exec.Cmd, io.WriteCloser) {
		cmd := exec.CommandContext(ctx, exe, "-test.run=^TestRegionalCluster$", "-test.timeout=25s")
		cmd.Env = append(processLabEnv(l.backend), "SAHARA_REPLICA_WORKER="+mode, "SAHARA_REPLICA_DB="+string(l.backend), "SAHARA_REPLICA_FILE="+path, "SAHARA_REPLICA_WID="+id)
		input, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		stream, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err = cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			input.Close()
			if cmd.ProcessState == nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}
		})
		line, err := bufio.NewReader(stream).ReadString('\n')
		if err != nil || strings.TrimSpace(line) != marker {
			t.Fatalf("%s child not ready: %v %q", mode, err, line)
		}
		return cmd, input
	}
	oldID, committedID := uuid.NewString(), uuid.NewString()
	a, barrier := begin("before", "uncommitted", oldID)
	b, _ := begin("after", "waiting", committedID)
	if running != nil {
		running(a.Process.Pid, b.Process.Pid)
	}
	if _, err = io.WriteString(barrier, "exit\n"); err != nil {
		t.Fatal(err)
	}
	for i, child := range []*exec.Cmd{a, b} {
		var stopped *exec.ExitError
		if !errors.As(child.Wait(), &stopped) || stopped.ExitCode() != 41+i {
			t.Fatalf("child %d unexpected exit %v", i, child.ProcessState)
		}
	}
	if stopped != nil {
		stopped()
	}
	lease := acquireEventually(t, ctx, l, s, uuid.NewString(), time.Minute)
	if lease.Position != 1 || lease.Epoch != 4 {
		t.Fatal(lease)
	}
	if err = l.Apply(ctx, Lease{Scope: s, Epoch: 2, Worker: oldID}, 2); !errors.Is(err, ErrFenced) {
		t.Fatal("stale worker", err)
	}
	if running != nil {
		restarted, _ := begin("rejoin", "fenced", committedID)
		if err = restarted.Wait(); err != nil {
			t.Fatal("stale worker failed to rejoin safely", err)
		}
	}
	if err = l.Apply(ctx, lease, 2); err != nil {
		t.Fatal(err)
	}
	t.Log("overlap: workers=2 exits=41,42 checkpoint=1 resumed=2 stale_effects=0")
	return lease
}

func TestRegionalCluster(t *testing.T) {
	if mode := os.Getenv("SAHARA_REPLICA_WORKER"); mode != "" {
		workerOverlap(t, mode)
		return
	}
	t.Run("SQLite", func(t *testing.T) { clusterContract(t, SQLite) })
	t.Run("PostgreSQL", func(t *testing.T) {
		clusterContract(t, Postgres)
		checkUpgrade(t, historyTarget(t, Postgres), Postgres)
	})
}

func clusterContract(t *testing.T, backend Backend) {
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "regional-cluster.db")
	root, err := Open(ctx, apiDB(t, backend, path), backend)
	if err != nil {
		t.Fatal(err)
	}
	s, in := syntheticCommit()
	cfg, err := root.Enroll(ctx, s, ownerA, uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	l := boundLedger(t, root, cfg.Writer)
	m, err := Open(ctx, apiDB(t, backend, path), backend)
	if err != nil {
		t.Fatal(err)
	}
	m = boundLedger(t, m, cfg.Writer)
	if _, err = root.Accept(ctx, s, in); !errors.Is(err, ErrFenced) {
		t.Fatal("unbound write", err)
	}
	if _, err = root.Acquire(ctx, s, uuid.NewString(), time.Second); !errors.Is(err, ErrFenced) {
		t.Fatal("unbound claim", err)
	}
	replicas := make([]*Replica, 2)
	servers := make([]*httptest.Server, 2)
	allow := func(r *http.Request, scope enterprise.EventScope, op string) bool {
		return scope == s && r.Header.Get("X-Lab-Scope") == "exercise"
	}
	decide := func(ctx context.Context, c Control, input enterprise.EventInput) (Commit, error) {
		if c.Scope != s {
			return Commit{}, enterprise.ErrScope
		}
		prepared := in
		if input.Observation.EventID != in.Input.Observation.EventID {
			prepared.Case = nil
		}
		return prepared, nil
	}
	for i, sqlInstance := range []*Ledger{l, m} {
		replicas[i], err = NewReplica(sqlInstance, uuid.NewString(), allow, decide)
		if err != nil {
			t.Fatal(err)
		}
		servers[i] = httptest.NewTLSServer(replicas[i])
		defer servers[i].Close()
	}
	type outcome struct {
		status int
		retry  bool
		body   []byte
	}
	call := func(i int, method, path string, v any, allowed bool) outcome {
		data, _ := json.Marshal(v)
		req, err := http.NewRequestWithContext(ctx, method, servers[i].URL+path, bytes.NewReader(data))
		if err != nil {
			t.Error(err)
			return outcome{}
		}
		if allowed {
			req.Header.Set("X-Lab-Scope", "exercise")
		}
		resp, err := servers[i].Client().Do(req)
		if err != nil {
			t.Error(err)
			return outcome{}
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Error(err)
		}
		return outcome{resp.StatusCode, resp.Header.Get("X-Sahara-Replay") == "true", raw}
	}
	if r := call(0, "GET", "/state", nil, false); r.status != 403 || len(r.body) > 0 {
		t.Fatal("unauthorized read", r.status)
	}
	trial := Change{Operation: uuid.NewString(), Action: "trial", Expected: 1, Digest: strings.Repeat("c", 64)}
	for _, test := range []struct {
		path  string
		input any
	}{{"/changes", trial}, {"/observations", in.Input}} {
		var wg sync.WaitGroup
		replies := make(chan outcome, 24)
		start := make(chan struct{})
		for i := range 24 {
			wg.Go(func() { <-start; replies <- call(i%2, "POST", test.path, test.input, true) })
		}
		close(start)
		wg.Wait()
		close(replies)
		effects := 0
		for r := range replies {
			if r.status != 200 {
				t.Fatalf("%s HTTP %d", test.path, r.status)
			}
			if !r.retry {
				effects++
			}
			if test.path == "/observations" {
				var x Result
				if json.Unmarshal(r.body, &x) != nil || x.Sequence != 1 || x.Reply != in.Reply || x.Replayed != r.retry {
					t.Fatal("response mismatch")
				}
			}
		}
		if effects != 1 {
			t.Fatal("repeat effects", effects)
		}
	}
	forged := trial
	forged.Digest = strings.Repeat("b", 64)
	if call(1, "POST", "/changes", forged, true).status != 409 {
		t.Fatal("operation reused")
	}
	next := in
	next.Input.Observation.EventID[15] = 44
	next.Case = nil
	if _, _, err = l.Update(ctx, Change{Operation: uuid.NewString(), Expected: 2, Action: "promote", Digest: trial.Digest}); err != nil {
		t.Fatal(err)
	}
	stale := int64(2)
	if _, err = m.accept(ctx, s, next, &stale); !errors.Is(err, ErrConflict) {
		t.Fatal("stale decision", err)
	}
	for i, c := range []Change{
		{Operation: uuid.NewString(), Expected: 3, Action: "rules", Cursor: 1},
		{Operation: uuid.NewString(), Expected: 4, Action: "trial", Digest: forged.Digest},
		{Operation: uuid.NewString(), Expected: 5, Action: "rollback", Digest: forged.Digest},
	} {
		if call(i%2, "POST", "/changes", c, true).status != 200 {
			t.Fatal("change", i)
		}
	}
	if r := call(1, "POST", "/changes", trial, true); r.status != 200 || !r.retry {
		t.Fatal("lost reply")
	}
	var state Control
	if r := call(0, "GET", "/state", nil, true); r.status != 200 || json.Unmarshal(r.body, &state) != nil || state.Plan != trial.Digest || state.Trial != "" || state.Rules != 1 || state.Revision != 6 {
		t.Fatal("shared state", state)
	}
	if r := call(0, "POST", "/observations", next.Input, true); r.status != 200 || r.retry {
		t.Fatal(r.status)
	}
	a, b := replicas[0].Metrics(), replicas[1].Metrics()
	if a.Instance == b.Instance || a.Commits+b.Commits != 6 || a.Replays+b.Replays != 47 {
		t.Fatal("instance totals", a, b)
	}
	t.Logf("api instances=2 submitted=2x24 idempotent effects=2 total committed=%d replays=%d", a.Commits+b.Commits, a.Replays+b.Replays)
	token := runOverlap(t, ctx, m, path, s)
	checkpoint, err := l.Snapshot(ctx, s)
	if err != nil || checkpoint.Position != 2 || checkpoint.Summary.CaseRevisions != 1 || checkpoint.Summary.Pending != 0 {
		t.Fatal("checkpoint", err)
	}
	next.Input.Observation.EventID[15] = 45
	if _, err = l.Accept(ctx, s, next); err != nil {
		t.Fatal(err)
	}
	if _, err = l.Freeze(ctx, checkpoint, ownerB, uuid.NewString()); !errors.Is(err, ErrConflict) {
		t.Fatal("stale cut", err)
	}
	before, err := l.Snapshot(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	frozen, err := l.Freeze(ctx, before, ownerB, uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	if err = m.Apply(ctx, token, 3); !errors.Is(err, ErrFenced) {
		t.Fatal("old worker during freeze", err)
	}
	if call(1, "POST", "/observations", next.Input, true).status != 409 {
		t.Fatal("frozen writer")
	}
	if _, err = root.Activate(ctx, frozen, ownerB, uuid.NewString(), ""); !errors.Is(err, ErrFenced) {
		t.Fatal("missing witness")
	}
	activated, err := root.Activate(ctx, frozen, ownerB, uuid.NewString(), uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.Accept(ctx, s, next); !errors.Is(err, ErrFenced) {
		t.Fatal("stale owner")
	}
	remote := boundLedger(t, root, activated.Control.Writer)
	if _, _, err = m.Update(ctx, Change{Operation: uuid.NewString(), Expected: activated.Control.Revision, Action: "rules", Cursor: 2}); !errors.Is(err, ErrFenced) {
		t.Fatal("old configuration writer", err)
	}
	if r, err := remote.Accept(ctx, s, next); err != nil || !r.Replayed {
		t.Fatal("repeat after handoff", err)
	}
	if _, err = remote.Acquire(ctx, s, uuid.NewString(), time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err = root.db.ExecContext(ctx, "UPDATE regional_edits SET result='{}' WHERE revision=2"); err != nil {
		t.Fatal(err)
	}
	if _, err = root.Snapshot(ctx, s); !errors.Is(err, ErrIntegrity) {
		t.Fatal("edit history corruption", err)
	}
}

func TestRegionalV2Upgrade(t *testing.T) {
	checkUpgrade(t, sqliteDB(t), SQLite)
}

func checkUpgrade(t *testing.T, db *sql.DB, b Backend) {
	ctx := t.Context()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for _, stmt := range schema {
		if _, err = tx.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	hash, err := schemaDigest(ctx, tx, b)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO regional_format VALUES(1,$1,$2)", version, hash); err != nil {
		t.Fatal(err)
	}
	s, in := syntheticCommit()
	if _, err = tx.ExecContext(ctx, "INSERT INTO regional_sites(site,home,seq,head) VALUES($1,$2,0,'')", partition(s), s.Binding.Key()); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	l, err := Open(ctx, db, b)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = l.Accept(ctx, s, in); err != nil {
		t.Fatal(err)
	}
	if _, err = l.Enroll(ctx, s, ownerA, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	if cut, err := l.Snapshot(ctx, s); err != nil || cut.Summary.Events != 1 {
		t.Fatal("migration", err)
	}
	if _, err = db.ExecContext(ctx, "UPDATE regional_sites SET controlled=0"); err != nil {
		t.Fatal(err)
	}
	if _, err = l.Accept(ctx, s, in); !errors.Is(err, ErrIntegrity) {
		t.Fatal("binding mismatch", err)
	}
	if _, err = db.ExecContext(ctx, "UPDATE regional_sites SET controlled=1"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, "UPDATE regional_control SET rules=9"); err != nil {
		t.Fatal(err)
	}
	if _, err = boundLedger(t, l, Writer{s, ownerA, 1}).Current(ctx); !errors.Is(err, ErrIntegrity) {
		t.Fatal("state mismatch", err)
	}
}
