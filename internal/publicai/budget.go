package publicai

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/privacy"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	_ "modernc.org/sqlite"
)

const (
	maxBudgetSubjects = 4096
	maxWindowSamples  = 4096
	budgetTimeout     = 2 * time.Second
	budgetSchema      = `
CREATE TABLE budget_meta (
 id INTEGER PRIMARY KEY CHECK(id=1), binding TEXT NOT NULL, day TEXT NOT NULL, high_ns INTEGER NOT NULL
) STRICT;
CREATE TABLE budget_daily (
 subject TEXT PRIMARY KEY CHECK(length(subject)=64),
 dimension TEXT NOT NULL CHECK(dimension IN ('key','ip')),
 calls INTEGER NOT NULL CHECK(calls>0), tokens INTEGER NOT NULL CHECK(tokens>0)
) STRICT, WITHOUT ROWID;
CREATE TABLE budget_window (
 category TEXT NOT NULL CHECK(category IN ('models','inference')),
 subject TEXT NOT NULL CHECK(length(subject)=64),
 latest_ns INTEGER NOT NULL, samples BLOB NOT NULL, PRIMARY KEY(category,subject)
) STRICT, WITHOUT ROWID;
CREATE INDEX budget_expiry ON budget_window(latest_ns);
PRAGMA user_version=1;`
)

var (
	errQuota       = errors.New("public AI quota reached")
	errBudget      = errors.New("public AI budget database is unavailable or incompatible")
	errBudgetClock = errors.New("public AI budget clock predates its recorded UTC day")
)

type budgetStore struct {
	db           *sql.DB
	path         string
	info         os.FileInfo
	binding, key string
	now          func() time.Time
}

// Open a dedicated local store. Only domain-separated HMAC references, UTC
// timestamps and counts belong in this file. A changed key or node identity
// must not silently grant a fresh budget.
func openBudget(dir, sensorID, privacyKey string, now func() time.Time) (*budgetStore, error) {
	if dir == "" || sensorID == "" || len(privacyKey) < 32 {
		return nil, errBudget
	}
	path, err := filepath.Abs(filepath.Join(dir, "publicai-budget.db"))
	if err != nil {
		return nil, err
	}
	if err := privatefile.PrepareStateDatabase(path); err != nil {
		return nil, err
	}
	created := false
	if _, err := privatefile.StatRegular(path); errors.Is(err, os.ErrNotExist) {
		f, err := privatefile.CreateExclusive(path)
		if err == nil {
			created = true
			if err := f.Close(); err != nil {
				return nil, err
			}
		} else if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	fi, err := privatefile.StatRegular(path)
	if err != nil {
		return nil, err
	}
	query := url.Values{
		"mode": {"rw"}, "_txlock": {"immediate"},
		"_pragma": {"busy_timeout(1500)", "trusted_schema(OFF)", "journal_mode(WAL)", "synchronous(FULL)", "secure_delete(ON)", "journal_size_limit(4194304)"},
	}
	dsn, err := sqliteutil.DSN(path, query)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	store := &budgetStore{db: db, path: path, info: fi, key: privacyKey, now: now,
		binding: privacy.Digest(privacyKey, "publicai-budget-binding-v1:"+sensorID, 64)}
	if !store.available() {
		_ = db.Close()
		return nil, errBudget
	}
	if err := store.initialize(created); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("open public AI budget: %w", err)
	}
	return store, nil
}

func (b *budgetStore) initialize(created bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	switch {
	case version == 0 && created:
		if _, err := tx.ExecContext(ctx, budgetSchema); err != nil {
			return err
		}
		now := b.now().UTC()
		if _, err := tx.ExecContext(ctx, "INSERT INTO budget_meta VALUES(1,?,?,?)", b.binding, now.Format(time.DateOnly), now.UnixNano()); err != nil {
			return err
		}
	case version != 1:
		return errBudget
	}
	var integrity string
	if err := tx.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&integrity); err != nil || integrity != "ok" {
		return errBudget
	}
	if _, err := b.advance(ctx, tx); err != nil {
		return err
	}
	var callsDelta, tokensDelta, rows int64
	if err := tx.QueryRowContext(ctx, `SELECT
 COALESCE(sum(CASE dimension WHEN 'key' THEN calls ELSE -calls END),0),
 COALESCE(sum(CASE dimension WHEN 'key' THEN tokens ELSE -tokens END),0), count(*)
 FROM budget_daily`).Scan(&callsDelta, &tokensDelta, &rows); err != nil || callsDelta != 0 || tokensDelta != 0 || rows > maxBudgetSubjects {
		return errBudget
	}
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(n),0) FROM
 (SELECT count(*) AS n FROM budget_window GROUP BY category)`).Scan(&rows); err != nil || rows > maxBudgetSubjects {
		return errBudget
	}
	return tx.Commit()
}

func (b *budgetStore) available() bool {
	fi, err := privatefile.StatRegular(b.path)
	if err != nil || !os.SameFile(fi, b.info) || privatefile.CheckDirectory(filepath.Dir(b.path)) != nil {
		return false
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := privatefile.StatRegular(b.path + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return false
		}
	}
	return true
}

// UTC rollover and expiry occur in the same writer transaction as admission.
// Short backwards adjustments freeze the sliding window. Crossing back into
// an earlier UTC day fails closed until the clock catches up.
func (b *budgetStore) advance(ctx context.Context, tx *sql.Tx) (time.Time, error) {
	var day string
	var high int64
	if err := tx.QueryRowContext(ctx, "SELECT day,high_ns FROM budget_meta WHERE id=1 AND binding=?", b.binding).Scan(&day, &high); err != nil {
		return time.Time{}, errBudget
	}
	now := b.now().UTC()
	today := now.Format(time.DateOnly)
	if day != time.Unix(0, high).UTC().Format(time.DateOnly) {
		return time.Time{}, errBudget
	}
	if today < day {
		return time.Time{}, errBudgetClock
	}
	if today > day {
		if _, err := tx.ExecContext(ctx, "DELETE FROM budget_daily"); err != nil {
			return time.Time{}, err
		}
	}
	if now.UnixNano() < high {
		now = time.Unix(0, high).UTC()
	}
	if _, err := tx.ExecContext(ctx, "UPDATE budget_meta SET day=?,high_ns=? WHERE id=1", today, now.UnixNano()); err != nil {
		return time.Time{}, err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM budget_window WHERE latest_ns<=?", now.Add(-time.Minute).UnixNano()); err != nil {
		return time.Time{}, err
	}
	return now, nil
}

// BEGIN IMMEDIATE serializes read-modify-write across processes on the same
// private local volume. No database lock is held during network I/O.
func (b *budgetStore) update(ctx context.Context, action func(context.Context, *sql.Tx, time.Time) error) error {
	if !b.available() {
		return errBudget
	}
	ctx, cancel := context.WithTimeout(ctx, budgetTimeout)
	defer cancel()
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now, err := b.advance(ctx, tx)
	if err != nil {
		return err
	}
	if err := action(ctx, tx, now); err != nil {
		return err
	}
	return tx.Commit()
}

func (b *budgetStore) subject(kind, id string) string {
	return privacy.Digest(b.key, "publicai-budget-v1:"+kind+":"+id, 64)
}

// A compact, bounded timestamp list retains the exact rolling minute across
// restarts, including when a UTC date changes within the active window.
func (b *budgetStore) allow(ctx context.Context, category, peer string, limit int) error {
	subject := b.subject("minute-"+category, peer)
	return b.update(ctx, func(ctx context.Context, tx *sql.Tx, now time.Time) error {
		var raw []byte
		var latest int64
		var samples []int64
		err := tx.QueryRowContext(ctx, "SELECT samples,latest_ns FROM budget_window WHERE category=? AND subject=?", category, subject).Scan(&raw, &latest)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			var subjects int
			if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM budget_window WHERE category=?", category).Scan(&subjects); err != nil {
				return err
			}
			if subjects >= maxBudgetSubjects {
				return errQuota
			}
		case err != nil:
			return err
		default:
			if len(raw) > 1+21*maxWindowSamples || json.Unmarshal(raw, &samples) != nil || len(samples) == 0 ||
				len(samples) > maxWindowSamples || !slices.IsSorted(samples) || samples[len(samples)-1] != latest || latest > now.UnixNano() {
				return errBudget
			}
		}
		start := now.Add(-time.Minute).UnixNano()
		for len(samples) > 0 && samples[0] <= start {
			samples = samples[1:]
		}
		if len(samples) >= limit {
			return errQuota
		}
		samples = append(samples, now.UnixNano())
		encoded, err := json.Marshal(samples)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO budget_window VALUES(?,?,?,?)
 ON CONFLICT(category,subject) DO UPDATE SET latest_ns=excluded.latest_ns,samples=excluded.samples`, category, subject, now.UnixNano(), encoded)
		return err
	})
}

type reservation struct {
	day      string
	subjects [2]string
	tokens   int
}

func (s *Server) reserve(ctx context.Context, key, peer string, tokens int) (reservation, error) {
	r := reservation{tokens: tokens, subjects: [2]string{s.budget.subject("key", key), s.budget.subject("ip", peer)}}
	err := s.budget.update(ctx, func(ctx context.Context, tx *sql.Tx, now time.Time) error {
		r.day = now.Format(time.DateOnly)
		for i, lim := range [...]struct {
			kind          string
			calls, tokens int
		}{
			{"key", s.Config.KeyDailyCalls, s.Config.KeyDailyTokens},
			{"ip", s.Config.IPDailyCalls, s.Config.IPDailyTokens},
		} {
			if lim.tokens > 0 && tokens > lim.tokens {
				return errQuota
			}
			result, err := tx.ExecContext(ctx, `INSERT INTO budget_daily VALUES(?,?,1,?)
 ON CONFLICT(subject) DO UPDATE SET calls=calls+1,tokens=tokens+excluded.tokens
 WHERE (?<=0 OR calls<?) AND (?<=0 OR tokens<=?-excluded.tokens)`, r.subjects[i], lim.kind, tokens, lim.calls, lim.calls, lim.tokens, lim.tokens)
			if err != nil {
				return err
			}
			n, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if n != 1 {
				return errQuota
			}
		}
		var used int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM budget_daily").Scan(&used); err != nil {
			return err
		}
		if used > maxBudgetSubjects {
			return errQuota
		}
		return nil
	})
	return r, err
}

// A failed evidence admission refunds both dimensions, even if the original
// HTTP request was canceled. A previous day's refund never touches today's
// counters. An interrupted process keeps its last durable reservation.
func (b *budgetStore) refund(ctx context.Context, r reservation) error {
	return b.update(ctx, func(ctx context.Context, tx *sql.Tx, now time.Time) error {
		if now.Format(time.DateOnly) != r.day {
			return nil
		}
		for _, subject := range r.subjects {
			result, err := tx.ExecContext(ctx, "DELETE FROM budget_daily WHERE subject=? AND calls=1 AND tokens=?", subject, r.tokens)
			if err != nil {
				return err
			}
			n, err := result.RowsAffected()
			if err != nil {
				return err
			}
			if n == 1 {
				continue
			}
			result, err = tx.ExecContext(ctx, "UPDATE budget_daily SET calls=calls-1,tokens=tokens-? WHERE subject=? AND calls>1 AND tokens>?", r.tokens, subject, r.tokens)
			if err != nil {
				return err
			}
			if n, err = result.RowsAffected(); err != nil || n != 1 {
				return errBudget
			}
		}
		return nil
	})
}

func (s *Server) budgetUnavailable(w http.ResponseWriter) {
	s.budgetFailures.Add(1)
	w.Header().Set("Retry-After", "5")
	writeError(w, http.StatusServiceUnavailable, "budget_unavailable", "Service temporarily unavailable.")
}

func (s *Server) budgetStatus(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), budgetTimeout)
	defer cancel()
	b := s.budget
	now := b.now().UTC()
	var day string
	var high, keys, ips, calls, tokens, models, inference int64
	err := b.db.QueryRowContext(ctx, `SELECT day, high_ns,
 (SELECT COUNT(*) FROM budget_daily WHERE dimension='key'),
 (SELECT COUNT(*) FROM budget_daily WHERE dimension='ip'),
 (SELECT COALESCE(SUM(calls),0) FROM budget_daily WHERE dimension='key'),
 (SELECT COALESCE(SUM(tokens),0) FROM budget_daily WHERE dimension='key'),
 (SELECT COUNT(*) FROM budget_window WHERE category='models' AND latest_ns>MAX(high_ns,?1)-?2),
 (SELECT COUNT(*) FROM budget_window WHERE category='inference' AND latest_ns>MAX(high_ns,?1)-?2)
 FROM budget_meta WHERE id=1 AND binding=?3`, now.UnixNano(), time.Minute.Nanoseconds(), b.binding).Scan(&day, &high, &keys, &ips, &calls, &tokens, &models, &inference)
	status := map[string]any{
		"status": "unavailable", "storage_errors": s.budgetFailures.Load(), "refund_errors": s.budgetRefundFailures.Load(),
		"refusals": s.budgetRefusals.Load(), "capacity": maxBudgetSubjects, "day_utc": now.Format(time.DateOnly),
	}
	if err != nil || !b.available() || day > now.Format(time.DateOnly) || day != time.Unix(0, high).UTC().Format(time.DateOnly) {
		writeJSON(w, http.StatusServiceUnavailable, status)
		return
	}
	if day < now.Format(time.DateOnly) {
		keys, ips, calls, tokens = 0, 0, 0, 0
	}
	status["status"] = "readable"
	status["daily"] = map[string]int64{"keys": keys, "sources": ips, "calls": calls, "tokens": tokens}
	status["minute_sources"] = map[string]int64{"models": models, "inference": inference}
	status["limits"] = map[string]int{
		"key_calls": s.Config.KeyDailyCalls, "key_tokens": s.Config.KeyDailyTokens,
		"source_calls": s.Config.IPDailyCalls, "source_tokens": s.Config.IPDailyTokens,
		"models_per_minute": s.Config.ModelListPerMin, "inference_per_minute": s.Config.RequestsPerMinute,
	}
	writeJSON(w, http.StatusOK, status)
}
