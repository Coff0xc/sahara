package federation

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	"github.com/Coff0xc/sahara/internal/storage"
	_ "modernc.org/sqlite"
)

const OfflineFile = "regional-drill.db"

// OfflineJournal persists the local grant, revocation latch, queue references
// and contiguous cursor atomically. Use a dedicated private directory and
// independent key. No sensor credentials or live control files are used.
type OfflineJournal struct {
	db       *sql.DB
	dir      string
	key      [32]byte
	expected string
}

func (j *OfflineJournal) Close() error { return j.db.Close() }

func (j *OfflineJournal) sign(raw []byte) []byte {
	mac := hmac.New(sha256.New, j.key[:])
	mac.Write([]byte("sahara-regional-drill-v1\x00"))
	mac.Write(raw)
	return mac.Sum(nil)
}

// Opening an existing directory never silently initializes a missing journal.
// Creation is exclusive. Verifying a checkpoint cannot create a fresh grant.
func OpenOffline(ctx context.Context, dir string, key [32]byte, grant OfflineGrant, create bool) (*OfflineJournal, error) {
	if !grant.valid() || key == ([32]byte{}) {
		return nil, ErrOffline
	}
	dir, err := storage.CanonicalDirectory(dir)
	if err != nil {
		return nil, err
	}
	file := filepath.Join(dir, OfflineFile)
	if create {
		for _, suffix := range []string{"-journal", "-wal", "-shm"} {
			if _, err := os.Lstat(file + suffix); !errors.Is(err, os.ErrNotExist) {
				return nil, ErrOffline
			}
		}
		f, err := privatefile.CreateExclusive(file)
		if err != nil {
			return nil, err
		}
		if err = f.Close(); err != nil {
			return nil, err
		}
	}
	for _, suffix := range []string{"", "-journal", "-wal", "-shm"} {
		f, err := storage.OpenPrivate(file + suffix)
		if err != nil {
			if suffix != "" {
				if _, e := os.Lstat(file + suffix); errors.Is(e, os.ErrNotExist) {
					continue
				}
			}
			return nil, ErrOffline
		}
		if err = f.Close(); err != nil {
			return nil, err
		}
	}
	dsn, err := sqliteutil.DSN(file, url.Values{"mode": {"rw"}, "_pragma": {"trusted_schema(OFF)", "busy_timeout(5000)", "synchronous(FULL)"}, "_txlock": {"immediate"}})
	if err != nil {
		return nil, err
	}
	expected, err := checksum(grant)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	j := &OfflineJournal{db, dir, key, expected}
	ok := false
	defer func() {
		if !ok {
			db.Close()
		}
	}()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if create {
		if _, err = tx.ExecContext(ctx, `CREATE TABLE offline_checkpoint(
            id INTEGER PRIMARY KEY CHECK(id=1), payload BLOB NOT NULL, mac BLOB NOT NULL)`); err != nil {
			return nil, err
		}
		initial := offlineState{Format: OfflineFormat, Grant: grant, Trusted: grant.Confirmed.UTC(), Contact: grant.Confirmed.UTC(), Link: "online", Pending: []OfflineItem{}}
		body, err := json.Marshal(initial)
		if err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO offline_checkpoint VALUES(1,?,?)", body, j.sign(body)); err != nil {
			return nil, err
		}
	} else {
		s, err := j.read(ctx, tx)
		if err != nil {
			return nil, err
		}
		s.pause()
		if err = j.save(ctx, tx, s); err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	ok = true
	return j, nil
}

func (j *OfflineJournal) read(ctx context.Context, tx *sql.Tx) (offlineState, error) {
	var s offlineState
	var raw, tag []byte
	if err := tx.QueryRowContext(ctx, "SELECT payload,mac FROM offline_checkpoint WHERE id=1 AND length(payload)<=1048576 AND length(mac)=32").Scan(&raw, &tag); err != nil {
		return s, err
	}
	if !hmac.Equal(j.sign(raw), tag) || json.Unmarshal(raw, &s) != nil || s.Format != OfflineFormat {
		return offlineState{}, ErrOffline
	}
	h, err := checksum(s.Grant)
	if err != nil || h != j.expected {
		return offlineState{}, ErrOffline
	}
	return s, nil
}

func (j *OfflineJournal) save(ctx context.Context, tx *sql.Tx, s offlineState) error {
	raw, err := json.Marshal(s)
	if err != nil || len(raw) > 1<<20 {
		return ErrOffline
	}
	result, err := tx.ExecContext(ctx, "UPDATE offline_checkpoint SET payload=?,mac=? WHERE id=1", raw, j.sign(raw))
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return ErrOffline
	}
	return nil
}

func (j *OfflineJournal) Advance(ctx context.Context, step OfflineStep) (OfflineResult, error) {
	var empty OfflineResult
	if !step.valid() {
		return empty, ErrOffline
	}
	tx, err := j.db.BeginTx(ctx, nil)
	if err != nil {
		return empty, err
	}
	defer tx.Rollback()
	s, err := j.read(ctx, tx)
	if err != nil {
		return empty, err
	}
	free, err := storage.Available(j.dir)
	if err != nil {
		free = 0
	}
	out, err := s.apply(step, free)
	if err != nil {
		return empty, err
	}
	if err = j.save(ctx, tx, s); err != nil {
		return empty, err
	}
	if err = tx.Commit(); err != nil {
		return empty, err
	}
	return out, nil
}
