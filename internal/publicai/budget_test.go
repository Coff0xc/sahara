package publicai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

func getBudgetPath(s *Server, path, peer, key string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", path, nil)
	r.RemoteAddr = peer
	r.Header.Set("X-Forwarded-For", "127.0.0.1")
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

func TestBudgetRestartAndLocalStatus(t *testing.T) {
	key := "sk-sahara-" + strings.Repeat("aa", 32)
	const peer = "192.0.2.161:1234"
	const input = "budget-redaction-fixture"
	body := map[string]any{"input": input}
	now := time.Now().UTC()
	cfg := DefaultConfig()
	cfg.Now = func() time.Time { return now }
	cfg.KeyDailyCalls, cfg.ModelListPerMin = 1, 1
	s, _, rt := fixture(t, cfg, key)
	if w := getBudgetPath(s, "/v1/models", peer, key); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := post(t, s, "/v1/responses", key, body, peer); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	second, err := New(rt, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if w := getBudgetPath(second, "/v1/models/"+cfg.Model, peer, key); w.Code != 429 || w.Header().Get("Retry-After") != "60" {
		t.Fatal("lost model window", w.Code)
	}
	if w := post(t, second, "/v1/responses", key, body, "192.0.2.162:1234"); w.Code != 429 || !strings.Contains(w.Body.String(), "insufficient_quota") {
		t.Fatal("lost daily quota", w.Code)
	}
	if w := getBudgetPath(second, "/_publicai/budget", peer, ""); w.Code != 404 {
		t.Fatal("public status disclosure", w.Code)
	}
	w := getBudgetPath(second, "/_publicai/budget", "[::1]:4555", "")
	var stats struct {
		Status   string
		Refusals int
		Daily    struct{ Keys, Sources, Calls, Tokens int }
		Minute   map[string]int `json:"minute_sources"`
	}
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &stats) != nil ||
		stats.Status != "readable" || stats.Refusals != 2 || stats.Daily.Keys != 1 || stats.Daily.Sources != 1 ||
		stats.Daily.Calls != 1 || stats.Daily.Tokens <= 0 || stats.Minute["models"] != 1 || stats.Minute["inference"] != 2 {
		t.Fatal("invalid local status", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), second.budget.subject("ip", "192.0.2.161")) || strings.Contains(w.Body.String(), second.budget.binding) {
		t.Fatal("status leaks internal references")
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		path := second.budget.path + suffix
		if _, err := privatefile.StatRegular(path); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range []string{key, input, "cred-ai-1", "192.0.2.16", rt.Config.PrivacyKey, rt.Config.SensorID} {
			if bytes.Contains(raw, []byte(item)) || strings.Contains(w.Body.String(), item) {
				t.Fatal("unexpected original value in quota storage or diagnostics")
			}
		}
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	for _, identity := range [][2]string{{"another-node", rt.Config.PrivacyKey}, {rt.Config.SensorID, strings.Repeat("q", 40)}} {
		if b, err := openBudget(rt.Config.StateDir, identity[0], identity[1], cfg.Now); !errors.Is(err, errBudget) {
			if b != nil {
				_ = b.db.Close()
			}
			t.Fatal("accepted a different budget identity", err)
		}
	}
}

func TestBudgetAfterProcessExit(t *testing.T) {
	// The child exits without running Close or a manual checkpoint.
	const childDir = "SAHARA_TEST_PUBLICAI_BUDGET_CHILD"
	const childExit = 17
	cfg := DefaultConfig()
	cfg.KeyDailyCalls = 1
	now := func() time.Time { return time.Date(2026, 1, 3, 12, 0, 0, 0, time.UTC) }
	open := func(dir string) *Server {
		b, err := openBudget(dir, "fixture-node", strings.Repeat("b", 40), now)
		if err != nil {
			t.Fatal(err)
		}
		return &Server{Config: cfg, budget: b}
	}
	if dir := os.Getenv(childDir); dir != "" {
		s := open(dir)
		if err := s.budget.allow(t.Context(), "inference", "fixture-peer", 1); err != nil {
			t.Fatal(err)
		}
		if _, err := s.reserve(t.Context(), "sample-key", "fixture-peer", 5); err != nil {
			t.Fatal(err)
		}
		os.Exit(childExit)
	}
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestBudgetAfterProcessExit$")
	cmd.Env = append(os.Environ(), childDir+"="+dir)
	out, err := cmd.CombinedOutput()
	var status *exec.ExitError
	if !errors.As(err, &status) || status.ExitCode() != childExit {
		t.Fatalf("child failed: %v %s", err, out)
	}
	s := open(dir)
	defer s.Close()
	if err := s.budget.allow(t.Context(), "inference", "fixture-peer", 1); !errors.Is(err, errQuota) {
		t.Fatal("lost minute limit on unclean exit", err)
	}
	if _, err := s.reserve(t.Context(), "sample-key", "other-peer", 5); !errors.Is(err, errQuota) {
		t.Fatal("lost daily limit on unclean exit", err)
	}
}

func TestBudgetConcurrentWriters(t *testing.T) {
	cfg := DefaultConfig()
	now := time.Now().UTC()
	cfg.Now = func() time.Time { return now }
	cfg.KeyDailyTokens = 15
	a, _, rt := fixture(t, cfg, "")
	b, err := New(rt, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	const writers = 20
	results := make(chan error, writers)
	for i := range writers {
		server := []*Server{a, b}[i%2]
		go func() {
			_, err := server.reserve(t.Context(), "fixture-key", fmt.Sprintf("peer-%d", i), 3)
			results <- err
		}()
	}
	var success int
	for range writers {
		err := <-results
		if err == nil {
			success++
		} else if !errors.Is(err, errQuota) {
			t.Error(err)
		}
	}
	var subjects, calls, tokens int
	err = a.budget.db.QueryRow("SELECT COUNT(*), SUM(calls), SUM(tokens) FROM budget_daily").Scan(&subjects, &calls, &tokens)
	if err != nil || success != 5 || subjects != 6 || calls != 10 || tokens != 30 {
		t.Fatal(success, subjects, calls, tokens, err)
	}
	// The second dimension refuses. The first dimension must roll back too.
	b.Config.IPDailyCalls = 1
	var peer string
	for i := range writers {
		p := fmt.Sprintf("peer-%d", i)
		var rows int
		if err := b.budget.db.QueryRow("SELECT count(*) FROM budget_daily WHERE subject=?", b.budget.subject("ip", p)).Scan(&rows); err != nil {
			t.Fatal(err)
		}
		if rows == 1 {
			peer = p
			break
		}
	}
	if _, err := b.reserve(t.Context(), "other-key", peer, 1); !errors.Is(err, errQuota) {
		t.Fatal(err)
	}
	if err := b.budget.db.QueryRow("SELECT count(*) FROM budget_daily").Scan(&subjects); err != nil || subjects != 6 {
		t.Fatal(subjects, err)
	}
}

func TestBudgetUTCRolloverRefundAndClock(t *testing.T) {
	cfg := DefaultConfig()
	start := time.Date(2026, 1, 3, 23, 59, 30, 0, time.UTC)
	now := start.In(time.FixedZone("non-UTC", 8*3600))
	cfg.Now = func() time.Time { return now }
	cfg.KeyDailyCalls = 1
	s, _, rt := fixture(t, cfg, "")
	ctx := t.Context()
	first, err := s.reserve(ctx, "k", "p", 2)
	if err != nil || first.day != "2026-01-03" {
		t.Fatal(first.day, err)
	}
	if err := s.budget.allow(ctx, "models", "p", 1); err != nil {
		t.Fatal(err)
	}
	now = start.Add(30 * time.Second)
	if err := s.budget.allow(ctx, "models", "p", 1); !errors.Is(err, errQuota) {
		t.Fatal("minute reset at midnight", err)
	}
	if _, err := s.reserve(ctx, "k", "p", 2); err != nil {
		t.Fatal(err)
	}
	if err := s.budget.refund(ctx, first); err != nil {
		t.Fatal(err)
	}
	if _, err := s.reserve(ctx, "k", "p", 2); !errors.Is(err, errQuota) {
		t.Fatal("stale refund modified new day", err)
	}
	now = start.Add(time.Minute)
	if err := s.budget.allow(ctx, "models", "p", 1); err != nil {
		t.Fatal(err)
	}
	now = now.Add(-time.Second)
	if err := s.budget.allow(ctx, "models", "p", 1); !errors.Is(err, errQuota) {
		t.Fatal("short rollback lost window", err)
	}
	now = start
	if _, err := s.reserve(ctx, "k", "p", 2); !errors.Is(err, errBudgetClock) {
		t.Fatal(err)
	}
	if w := getBudgetPath(s, "/_publicai/budget", "127.0.0.1:1234", ""); w.Code != 503 {
		t.Fatal(w.Code)
	}
	if other, err := New(rt, cfg); !errors.Is(err, errBudgetClock) {
		if other != nil {
			_ = other.Close()
		}
		t.Fatal("startup ignored clock rollback", err)
	}
	now = start.Add(time.Minute)
	if _, err := s.reserve(ctx, "k", "p", 2); !errors.Is(err, errQuota) {
		t.Fatal(err)
	}
}

func TestBudgetUnavailableBeforeStreamAndRefundFailure(t *testing.T) {
	key := "sk-sahara-" + strings.Repeat("77", 32)
	cfg := DefaultConfig()
	cfg.KeyDailyCalls = 1
	s, _, rt := fixture(t, cfg, key)
	execute := func(q string) {
		if _, err := s.budget.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	request := func() *httptest.ResponseRecorder {
		return post(t, s, "/v1/responses", key, map[string]any{"input": "fixture", "stream": true}, "192.0.2.7:5678")
	}
	unavailable := func() {
		t.Helper()
		w := request()
		if w.Code != 503 || w.Header().Get("Retry-After") != "5" || !strings.Contains(w.Body.String(), "budget_unavailable") ||
			strings.Contains(w.Body.String(), "data:") || strings.Contains(w.Body.String(), "fixture") {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	execute("PRAGMA query_only=ON")
	unavailable()
	execute("PRAGMA query_only=OFF")
	execute(`CREATE TRIGGER fixture_fail BEFORE INSERT ON budget_daily WHEN new.dimension='ip' BEGIN SELECT RAISE(ABORT,'fixture'); END`)
	unavailable()
	execute("DROP TRIGGER fixture_fail")
	saved := rt.Config.EvidenceKey
	rt.Config.EvidenceKey = "invalid"
	execute(`CREATE TRIGGER fixture_fail BEFORE DELETE ON budget_daily WHEN old.dimension='ip' BEGIN SELECT RAISE(ABORT,'fixture'); END`)
	unavailable()
	execute("DROP TRIGGER fixture_fail")
	rt.Config.EvidenceKey = saved
	if w := request(); w.Code != 429 {
		t.Fatal("refund failure erased reservation", w.Code)
	}
	status := getBudgetPath(s, "/_publicai/budget", "127.0.0.1:1234", "")
	var result struct {
		Errors       int `json:"storage_errors"`
		RefundErrors int `json:"refund_errors"`
		Daily        struct{ Keys, Sources, Calls int }
	}
	if json.Unmarshal(status.Body.Bytes(), &result) != nil || result.Errors != 3 || result.RefundErrors != 1 ||
		result.Daily.Calls != 1 || result.Daily.Keys != 1 || result.Daily.Sources != 1 {
		t.Fatal(status.Body.String())
	}
}

func TestBudgetWindowCapacityAndExpiry(t *testing.T) {
	now := time.Now().UTC()
	cfg := DefaultConfig()
	cfg.Now = func() time.Time { return now }
	s, _, _ := fixture(t, cfg, "")
	_, err := s.budget.db.Exec(`WITH RECURSIVE src(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM src WHERE n<?)
 INSERT INTO budget_window SELECT 'inference',printf('%064x',n),?,CAST(printf('[%d]',?) AS BLOB) FROM src`, maxBudgetSubjects, now.UnixNano(), now.UnixNano())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.budget.allow(t.Context(), "inference", "another", 1); !errors.Is(err, errQuota) {
		t.Fatal(err)
	}
	if err := s.budget.allow(t.Context(), "models", "another", 1); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	if err := s.budget.allow(t.Context(), "inference", "another", 1); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := s.budget.db.QueryRow("SELECT count(*) FROM budget_window").Scan(&rows); err != nil || rows != 1 {
		t.Fatal(rows, err)
	}
}

func TestBudgetRejectsUnknownState(t *testing.T) {
	dir := t.TempDir()
	f, err := privatefile.CreateExclusive(filepath.Join(dir, "publicai-budget.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if b, err := openBudget(dir, "test", strings.Repeat("p", 40), time.Now); !errors.Is(err, errBudget) {
		if b != nil {
			_ = b.db.Close()
		}
		t.Fatal("pre-existing empty state accepted", err)
	}
}
