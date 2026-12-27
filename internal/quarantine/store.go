package quarantine

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"time"

	"github.com/Coff0xc/sahara/internal/sqliteutil"
	_ "modernc.org/sqlite"
)

const (
	FileName      = "quarantine.db"
	maxDB         = 640 << 20
	createJournal = "CREATE TABLE journal (seq INTEGER PRIMARY KEY, sealed TEXT NOT NULL) STRICT"
	createBodies  = "CREATE TABLE bodies (seq INTEGER PRIMARY KEY, sealed TEXT NOT NULL) STRICT"
)

// A single writer transaction binds the prior head, state transition,
// encrypted body and receipt. No cleartext is inserted into SQLite.
func open(file string, readonly bool) (*sql.DB, error) {
	opts := url.Values{
		"mode":    {"rw"},
		"_txlock": {"immediate"},
		"_pragma": {"busy_timeout(3000)", "trusted_schema(OFF)", "temp_store(MEMORY)", "synchronous(FULL)", "secure_delete(ON)"},
	}
	if readonly {
		opts.Set("mode", "ro")
		opts.Del("_txlock")
		opts.Add("_pragma", "query_only(ON)")
	}
	dsn, err := sqliteutil.DSN(file, opts)
	if err != nil {
		return nil, ErrPrivate
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, ErrUnavailable
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func checkSchema(ctx context.Context, tx *sql.Tx, init bool) error {
	if init {
		for _, q := range []string{createJournal, createBodies, "PRAGMA user_version=1"} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return ErrUnavailable
			}
		}
	}
	var version, secure int
	var mode string
	if tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version) != nil || version != 1 ||
		tx.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode) != nil || mode != "delete" ||
		tx.QueryRowContext(ctx, "PRAGMA secure_delete").Scan(&secure) != nil || secure != 1 {
		return ErrInvalid
	}
	rows, err := tx.QueryContext(ctx, "SELECT type, name, sql FROM sqlite_schema LIMIT 3")
	if err != nil {
		return ErrInvalid
	}
	defer rows.Close()
	want := map[string]string{"bodies": createBodies, "journal": createJournal}
	for rows.Next() {
		var kind, name, definition string
		if rows.Scan(&kind, &name, &definition) != nil || kind != "table" || definition == "" || want[name] != definition {
			return ErrInvalid
		}
		delete(want, name)
	}
	if rows.Err() != nil || len(want) != 0 {
		return ErrInvalid
	}
	return nil
}

func load(ctx context.Context, tx *sql.Tx, k keys, now time.Time) (*ledger, error) {
	l := newLedger(k.vault)
	rows, err := tx.QueryContext(ctx, `SELECT seq, CASE WHEN length(CAST(sealed AS BLOB)) BETWEEN 1 AND ? THEN sealed END
        FROM journal ORDER BY seq LIMIT ?`, maxReceipt, MaxChanges+1)
	if err != nil {
		return nil, ErrInvalid
	}
	defer rows.Close()
	for rows.Next() {
		var seq int
		var seal string
		if rows.Scan(&seq, &seal) != nil || seq != l.sequence+1 || seq > MaxChanges || len(seal) > maxReceipt {
			return nil, ErrInvalid
		}
		raw, err := k.journal.Decrypt(seal)
		var r receipt
		if err != nil || !canonicalJSON(raw, &r) || r.Sequence != seq || seq == 1 && r.KeyPin != k.fingerprint ||
			l.apply(r, digest([]byte(seal))) != nil {
			return nil, ErrInvalid
		}
	}
	if rows.Err() != nil || l.sequence == 0 {
		return nil, ErrInvalid
	}
	if now.Before(l.last) {
		return nil, ErrTime
	}
	return l, nil
}

// Check every live body, including entries not present on the requested
// page. The body plaintext is only used to recompute the fixed characteristics.
func checkBodies(ctx context.Context, tx *sql.Tx, k keys, l *ledger) error {
	rows, err := tx.QueryContext(ctx, `SELECT seq, CASE WHEN length(CAST(sealed AS BLOB)) BETWEEN 1 AND ? THEN sealed END
        FROM bodies ORDER BY seq LIMIT ?`, maxCipher, MaxSamples+1)
	if err != nil {
		return ErrInvalid
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var seq int
		var seal string
		if rows.Scan(&seq, &seal) != nil || len(seal) > maxCipher {
			return ErrInvalid
		}
		e := l.live[seq]
		if e == nil || !validBody(e, seal, k) {
			return ErrInvalid
		}
		count++
	}
	if rows.Err() != nil || count != len(l.live) {
		return ErrInvalid
	}
	return nil
}

func validBody(e *entry, seal string, k keys) bool {
	if digest([]byte(seal)) != e.cipher {
		return false
	}
	raw, err := k.body.Decrypt(seal)
	defer clear(raw)
	return err == nil && int64(len(raw)) == e.Bytes && digest(raw) == e.SHA256 && shape(raw) == e.Shape
}

func save(ctx context.Context, tx *sql.Tx, k keys, l *ledger, r receipt, body string) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return ErrInvalid
	}
	seal, err := k.journal.Encrypt(raw)
	if err != nil || len(seal) > maxReceipt {
		return ErrUnavailable
	}
	if err = l.apply(r, digest([]byte(seal))); err != nil {
		return err
	}
	if r.Operation == "import" {
		if !validBody(l.live[r.Sequence], body, k) {
			return ErrInvalid
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO bodies(seq,sealed) VALUES(?,?)", r.Sequence, body); err != nil {
			return ErrUnavailable
		}
	} else if r.Operation == "expire" {
		res, err := tx.ExecContext(ctx, "DELETE FROM bodies WHERE seq=?", l.items[r.ID].seq)
		if err != nil {
			return ErrUnavailable
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return ErrInvalid
		}
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO journal(seq,sealed) VALUES(?,?)", r.Sequence, seal); err != nil {
		return ErrUnavailable
	}
	// Verify the exact tokens stored, before publishing this transaction.
	if !stored(ctx, tx, "SELECT sealed FROM journal WHERE seq=?", r.Sequence, seal) {
		return ErrInvalid
	}
	if body != "" && !stored(ctx, tx, "SELECT sealed FROM bodies WHERE seq=?", r.Sequence, body) {
		return ErrInvalid
	}
	return nil
}

func stored(ctx context.Context, tx *sql.Tx, query string, seq int, want string) bool {
	var got string
	return tx.QueryRowContext(ctx, query, seq).Scan(&got) == nil && got == want
}
