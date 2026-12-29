// Package siemimport reconciles authorized, already de-identified external
// observations in a dedicated local ledger. It has no network operations.
package siemimport

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	"github.com/google/uuid"
	_ "modernc.org/sqlite"
)

const (
	Version       = 1
	ledgerVersion = 2
	MaxBytes      = 4 << 20
	maxRecords    = 10000
	maxSequence   = int64(1 << 52)
	ledgerFile    = "external-observations.db"
)

var (
	ErrInput    = errors.New("invalid authorized de-identified observation batch")
	ErrLedger   = errors.New("external observation ledger unavailable or inconsistent")
	ErrConflict = errors.New("source authorization, cursor or event identity conflicts with previously accepted observations")
)

type Event struct {
	ID       string    `json:"event_id"`
	Sequence int64     `json:"sequence"`
	Observed time.Time `json:"observed_at"`
	Protocol string    `json:"protocol"`
	Outcome  string    `json:"outcome"`
}

// The source declares an inclusive sequence range within an observation
// stream. An absent sequence is unavailable, never an inferred observation.
type Batch struct {
	Version       int     `json:"schema_version"`
	Source        string  `json:"source_id"`
	Authorization string  `json:"authorization_id"`
	First         int64   `json:"first_sequence"`
	Through       int64   `json:"through_sequence"`
	Events        []Event `json:"events"`
}

type Receipt struct {
	Parent        string    `json:"supplements_batch_sha256,omitempty"`
	Verification  string    `json:"verification,omitempty"`
	Pruned        int       `json:"pruned"`
	Version       int       `json:"schema_version"`
	Source        string    `json:"source_id"`
	Authorization string    `json:"authorization_id"`
	First         int64     `json:"first_sequence"`
	Through       int64     `json:"through_sequence"`
	Accepted      int       `json:"accepted"`
	Missing       int64     `json:"unavailable_sequences"`
	SHA256        string    `json:"batch_sha256"`
	AcceptedAt    time.Time `json:"accepted_at"`
	Replay        bool      `json:"replay"`
}

type Source struct {
	Retained      int64            `json:"retained"`
	Pruned        int64            `json:"pruned"`
	ID            string           `json:"source_id"`
	Authorization string           `json:"authorization_id"`
	Through       int64            `json:"through_sequence"`
	Accepted      int64            `json:"accepted"`
	Missing       int64            `json:"unavailable_sequences"`
	Protocols     map[string]int64 `json:"by_protocol"`
	Outcomes      map[string]int64 `json:"by_outcome"`
}

type Report struct {
	Version  int       `json:"schema_version"`
	Scope    string    `json:"scope"`
	Sources  []Source  `json:"sources"`
	Receipts []Receipt `json:"receipts"`
}

func validID(text string) bool {
	id, err := uuid.Parse(text)
	return err == nil && id != uuid.Nil && id.String() == text
}

func exactFields(raw []byte, keys ...string) (map[string]json.RawMessage, bool) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || len(fields) != len(keys) {
		return nil, false
	}
	for _, k := range keys {
		if _, ok := fields[k]; !ok {
			return nil, false
		}
	}
	return fields, true
}

func exactBatch(raw []byte) bool {
	fields, ok := exactFields(raw, "schema_version", "source_id", "authorization_id", "first_sequence", "through_sequence", "events")
	if !ok {
		return false
	}
	var entries []json.RawMessage
	if json.Unmarshal(fields["events"], &entries) != nil || len(entries) > maxRecords {
		return false
	}
	for _, entry := range entries {
		if _, ok := exactFields(entry, "event_id", "sequence", "observed_at", "protocol", "outcome"); !ok {
			return false
		}
	}
	return true
}

func validEvent(e Event) bool {
	return validID(e.ID) && e.Observed.Year() >= 1970 && e.Observed.Year() <= 2100 &&
		slices.Contains([]string{"http", "ssh", "mcp", "ftp", "smtp", "mysql", "redis", "telnet", "dns", "postgresql", "smb", "rdp", "other", "unknown"}, e.Protocol) &&
		slices.Contains([]string{"success", "failure", "denied", "unknown"}, e.Outcome)
}

// Decode requires a bounded contract with no raw messages, addresses,
// credentials, URLs or arbitrary labels. Source and authorization IDs must
// be independently supplied by the local importing operator.
func Decode(input io.Reader, source, authorization string) (Batch, error) {
	raw, err := io.ReadAll(io.LimitReader(input, MaxBytes+1))
	if err != nil || len(raw) > MaxBytes || canonical.ValidateUniqueJSONKeys(raw) != nil || !exactBatch(raw) {
		return Batch{}, ErrInput
	}
	var b Batch
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&b) != nil || decoder.Decode(new(any)) != io.EOF ||
		!validID(source) || !validID(authorization) || b.Source != source || b.Authorization != authorization ||
		b.Version != Version || b.First < 1 || b.Through < b.First || b.Through > maxSequence ||
		b.Events == nil || len(b.Events) > maxRecords {
		return Batch{}, ErrInput
	}
	seen := make(map[string]bool, len(b.Events))
	last := b.First - 1
	for i := range b.Events {
		e := &b.Events[i]
		if !validEvent(*e) || e.Sequence <= last || e.Sequence > b.Through || seen[e.ID] {
			return Batch{}, ErrInput
		}
		e.Observed = e.Observed.UTC()
		seen[e.ID], last = true, e.Sequence
	}
	return b, nil
}

const schema = `
CREATE TABLE sources(id TEXT PRIMARY KEY, authorization TEXT NOT NULL, cursor INTEGER NOT NULL);
CREATE TABLE batches(source TEXT NOT NULL REFERENCES sources(id), first_seq INTEGER NOT NULL, through_seq INTEGER NOT NULL,
 accepted INTEGER NOT NULL, digest TEXT NOT NULL, accepted_at TEXT NOT NULL, PRIMARY KEY(source,first_seq));
CREATE TABLE records(source TEXT NOT NULL REFERENCES sources(id), sequence INTEGER NOT NULL, id TEXT NOT NULL,
 observed TEXT NOT NULL, protocol TEXT NOT NULL, outcome TEXT NOT NULL, PRIMARY KEY(source,sequence), UNIQUE(source,id));
PRAGMA user_version=1;`

const retirementSchema = `CREATE TABLE retired_records(
 source TEXT NOT NULL REFERENCES sources(id), sequence INTEGER NOT NULL, id TEXT NOT NULL,
 retired_at TEXT NOT NULL, PRIMARY KEY(source,sequence), UNIQUE(source,id)
);
PRAGMA user_version=2;`

func hasRetired(ctx context.Context, tx *sql.Tx) (bool, error) {
	var exists bool
	err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM main.sqlite_schema WHERE type='table' AND name='retired_records')").Scan(&exists)
	return exists, err
}

func open(ctx context.Context, dir string, write bool) (*sql.DB, error) {
	if dir == "" {
		return nil, ErrLedger
	}
	if write && privatefile.MkdirAll(dir) != nil || privatefile.CheckDirectory(dir) != nil {
		return nil, ErrLedger
	}
	path := filepath.Join(dir, ledgerFile)
	_, statErr := privatefile.StatRegular(path)
	if statErr != nil {
		if !write || !errors.Is(statErr, os.ErrNotExist) {
			return nil, ErrLedger
		}
		// Initial creation is exclusive. An unrelated existing directory
		// cannot silently become an import ledger.
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 0 {
			return nil, ErrLedger
		}
		if err := privatefile.WriteExclusive(path, nil); err != nil {
			return nil, ErrLedger
		}
	}
	if privatefile.CheckDatabase(path) != nil {
		return nil, ErrLedger
	}
	q := url.Values{"mode": {"rw"}, "_txlock": {"immediate"}, "_pragma": {"busy_timeout(2500)", "synchronous(FULL)", "trusted_schema(OFF)", "foreign_keys(ON)", "secure_delete(ON)"}}
	if !write {
		q.Set("mode", "ro")
		q.Del("_txlock")
	}
	dsn, err := sqliteutil.DSN(path, q)
	if err != nil {
		return nil, ErrLedger
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, ErrLedger
	}
	db.SetMaxOpenConns(1)
	tx, err := db.BeginTx(ctx, nil)
	if err == nil {
		defer tx.Rollback()
		var version, tables int
		err = tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version)
		if err == nil && version == 0 && write {
			err = tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE name NOT LIKE 'sqlite_%'").Scan(&tables)
			if err == nil && tables == 0 {
				_, err = tx.ExecContext(ctx, schema)
				version = Version
			}
		}
		if err == nil && version == Version && write {
			_, err = tx.ExecContext(ctx, retirementSchema)
			version = ledgerVersion
		}
		if err == nil && (version == Version || version == ledgerVersion || version == supplementVersion) {
			var check string
			if tx.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&check) != nil || check != "ok" {
				err = ErrLedger
			} else {
				err = tx.Commit()
			}
		} else {
			err = ErrLedger
		}
	}
	if err != nil {
		db.Close()
		return nil, ErrLedger
	}
	return db, nil
}

func Import(ctx context.Context, dir, source, authorization string, input io.Reader, now time.Time) (Receipt, error) {
	return acceptBatch(ctx, dir, source, authorization, input, now, false, false)
}

func Supplement(ctx context.Context, dir, source, authorization string, input io.Reader, now time.Time, preview bool) (Receipt, error) {
	return acceptBatch(ctx, dir, source, authorization, input, now, true, preview)
}

func acceptBatch(ctx context.Context, dir, source, authorization string, input io.Reader, now time.Time, supplement, preview bool) (Receipt, error) {
	b, err := Decode(input, source, authorization)
	if err != nil {
		return Receipt{}, err
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return Receipt{}, ErrInput
	}
	sum := sha256.Sum256(raw)
	receipt := Receipt{Version: Version, Verification: "retained_digest_verified", Source: source, Authorization: authorization, First: b.First, Through: b.Through,
		Accepted: len(b.Events), Missing: b.Through - b.First + 1 - int64(len(b.Events)), SHA256: hex.EncodeToString(sum[:]), AcceptedAt: now.UTC()}
	if supplement {
		if receipt.Missing != 0 || receipt.Accepted == 0 {
			return Receipt{}, ErrInput
		}
		if exists, err := Exists(dir); err != nil || !exists {
			return Receipt{}, ErrConflict
		}
	}
	db, err := open(ctx, dir, !preview)
	if err != nil {
		return Receipt{}, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Receipt{}, ErrLedger
	}
	defer tx.Rollback()
	var cursor int64
	var bound string
	err = tx.QueryRowContext(ctx, "SELECT authorization,cursor FROM sources WHERE id=?", source).Scan(&bound, &cursor)
	if errors.Is(err, sql.ErrNoRows) {
		if supplement || b.First != 1 {
			return Receipt{}, ErrConflict
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO sources VALUES(?,?,0)", source, authorization); err != nil {
			return Receipt{}, ErrLedger
		}
	} else if err != nil {
		return Receipt{}, ErrLedger
	} else if bound != authorization {
		return Receipt{}, ErrConflict
	}
	if supplement {
		if b.Through > cursor {
			return Receipt{}, ErrConflict
		}
		s := Source{ID: source, Authorization: authorization, Through: cursor, Protocols: map[string]int64{}, Outcomes: map[string]int64{}}
		var history []Receipt
		if err := reconcile(ctx, tx, &s, &history); err != nil {
			return Receipt{}, err
		}
		for _, prior := range history {
			if prior.Parent != "" && prior.SHA256 == receipt.SHA256 {
				prior.Replay = true
				return prior, nil
			}
			if prior.Parent == "" && b.First >= prior.First && b.Through <= prior.Through {
				receipt.Parent = prior.SHA256
			}
		}
		if receipt.Parent == "" {
			return Receipt{}, ErrConflict
		}
		if preview {
			retired, err := hasRetired(ctx, tx)
			if err != nil {
				return Receipt{}, ErrLedger
			}
			for _, e := range b.Events {
				for _, table := range []string{"records", "retired_records"} {
					if table == "retired_records" && !retired {
						continue
					}
					var duplicate bool
					if tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM "+table+" WHERE source=? AND (sequence=? OR id=?))", source, e.Sequence, e.ID).Scan(&duplicate) != nil {
						return Receipt{}, ErrLedger
					}
					if duplicate {
						return Receipt{}, ErrConflict
					}
				}
			}
			return receipt, nil
		}
	} else if b.First <= cursor {
		var digest, timestamp string
		if err := tx.QueryRowContext(ctx, "SELECT digest,accepted_at FROM batches WHERE source=? AND first_seq=?", source, b.First).Scan(&digest, &timestamp); err != nil || digest != receipt.SHA256 {
			return Receipt{}, ErrConflict
		}
		receipt.AcceptedAt, err = time.Parse(time.RFC3339Nano, timestamp)
		if err != nil {
			return Receipt{}, ErrLedger
		}
		receipt.Replay = true
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM retired_records WHERE "+receiptScope(ctx, tx, "retired_records", receipt), source, b.First, b.Through).Scan(&receipt.Pruned); err != nil {
			return Receipt{}, ErrLedger
		}
		if receipt.Pruned > 0 {
			if receipt.Pruned != receipt.Accepted {
				return Receipt{}, ErrLedger
			}
			receipt.Verification = "records_pruned"
		} else {
			stored, err := batchRecords(ctx, tx, receipt)
			if err != nil || len(stored.Events) != receipt.Accepted || !digestMatches(stored, receipt.SHA256) {
				return Receipt{}, ErrLedger
			}
		}
		return receipt, nil
	}
	if !supplement && b.First != cursor+1 {
		return Receipt{}, ErrConflict
	}
	for _, e := range b.Events {
		var retired bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM retired_records WHERE source=? AND (id=? OR sequence=?))", source, e.ID, e.Sequence).Scan(&retired); err != nil {
			return Receipt{}, ErrLedger
		}
		if retired {
			return Receipt{}, ErrConflict
		}
		result, err := tx.ExecContext(ctx, "INSERT INTO records VALUES(?,?,?,?,?,?) ON CONFLICT DO NOTHING", source, e.Sequence, e.ID, e.Observed.Format(time.RFC3339Nano), e.Protocol, e.Outcome)
		if err != nil {
			return Receipt{}, ErrLedger
		}
		n, err := result.RowsAffected()
		if err != nil || n != 1 {
			return Receipt{}, ErrConflict
		}
	}
	if supplement {
		if !hasSupplements(ctx, tx) {
			if _, err := tx.ExecContext(ctx, supplementSchema); err != nil {
				return Receipt{}, ErrLedger
			}
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO supplements VALUES(?,?,?,?,?,?)", source, b.First, b.Through, receipt.Parent, receipt.SHA256, receipt.AcceptedAt.Format(time.RFC3339Nano)); err != nil || tx.Commit() != nil {
			return Receipt{}, ErrLedger
		}
		return receipt, nil
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO batches VALUES(?,?,?,?,?,?)", source, b.First, b.Through, len(b.Events), receipt.SHA256, receipt.AcceptedAt.Format(time.RFC3339Nano)); err != nil {
		return Receipt{}, ErrLedger
	}
	if _, err := tx.ExecContext(ctx, "UPDATE sources SET cursor=? WHERE id=?", b.Through, source); err != nil || tx.Commit() != nil {
		return Receipt{}, ErrLedger
	}
	return receipt, nil
}

// Status checks each stored receipt against its normalized records, source
// coverage, and digest in one read transaction.
func Status(ctx context.Context, dir string) (Report, error) {
	db, err := open(ctx, dir, false)
	if err != nil {
		return Report{}, err
	}
	defer db.Close()
	return statusDB(ctx, db)
}

func statusDB(ctx context.Context, db *sql.DB) (Report, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Report{}, ErrLedger
	}
	defer tx.Rollback()
	out := Report{Version: Version, Scope: "operator_authorized_external_observations", Sources: []Source{}, Receipts: []Receipt{}}
	rows, err := tx.QueryContext(ctx, "SELECT id,authorization,cursor FROM sources ORDER BY id")
	if err != nil {
		return Report{}, ErrLedger
	}
	for rows.Next() {
		s := Source{Protocols: map[string]int64{}, Outcomes: map[string]int64{}}
		if rows.Scan(&s.ID, &s.Authorization, &s.Through) != nil || !validID(s.ID) || !validID(s.Authorization) || s.Through < 1 || s.Through > maxSequence {
			rows.Close()
			return Report{}, ErrLedger
		}
		out.Sources = append(out.Sources, s)
	}
	if rows.Err() != nil || rows.Close() != nil {
		return Report{}, ErrLedger
	}
	for i := range out.Sources {
		if err := reconcile(ctx, tx, &out.Sources[i], &out.Receipts); err != nil {
			return Report{}, err
		}
	}
	if tx.Commit() != nil {
		return Report{}, ErrLedger
	}
	return out, nil
}

func reconcile(ctx context.Context, tx *sql.Tx, s *Source, receipts *[]Receipt) error {
	rows, err := tx.QueryContext(ctx, "SELECT first_seq,through_seq,accepted,digest,accepted_at FROM batches WHERE source=? ORDER BY first_seq", s.ID)
	if err != nil {
		return ErrLedger
	}
	var own []Receipt
	cursor := int64(0)
	for rows.Next() {
		r := Receipt{Version: Version, Source: s.ID, Authorization: s.Authorization}
		var stamp string
		if rows.Scan(&r.First, &r.Through, &r.Accepted, &r.SHA256, &stamp) != nil || r.First != cursor+1 || r.Through < r.First || r.Through > s.Through ||
			r.Accepted < 0 || r.Accepted > maxRecords || int64(r.Accepted) > r.Through-r.First+1 {
			rows.Close()
			return ErrLedger
		}
		r.AcceptedAt, err = time.Parse(time.RFC3339Nano, stamp)
		if err != nil {
			rows.Close()
			return ErrLedger
		}
		r.Missing = r.Through - r.First + 1 - int64(r.Accepted)
		own = append(own, r)
		cursor = r.Through
	}
	if rows.Err() != nil || rows.Close() != nil || cursor != s.Through {
		return ErrLedger
	}
	retired, err := hasRetired(ctx, tx)
	if err != nil {
		return ErrLedger
	}
	if hasSupplements(ctx, tx) {
		fills, err := supplements(ctx, tx, s)
		if err != nil {
			return err
		}
		own = append(own, fills...)
	}
	for _, r := range own {
		b, err := batchRecords(ctx, tx, r)
		if err != nil {
			return err
		}
		if retired {
			if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM retired_records WHERE "+receiptScope(ctx, tx, "retired_records", r), s.ID, r.First, r.Through).Scan(&r.Pruned); err != nil {
				return ErrLedger
			}
		}
		if len(b.Events)+r.Pruned != r.Accepted {
			return ErrLedger
		}
		if r.Pruned > 0 {
			if r.Pruned != r.Accepted {
				return ErrLedger
			}
			r.Verification = "records_pruned"
		} else if !digestMatches(b, r.SHA256) {
			return ErrLedger
		} else {
			r.Verification = "retained_digest_verified"
		}
		for _, e := range b.Events {
			s.Protocols[e.Protocol]++
			s.Outcomes[e.Outcome]++
		}
		s.Accepted += int64(r.Accepted)
		s.Retained += int64(len(b.Events))
		s.Pruned += int64(r.Pruned)
		s.Missing += r.Missing
		if r.Parent != "" {
			s.Missing -= int64(r.Accepted)
		}
		*receipts = append(*receipts, r)
	}
	var count int64
	if tx.QueryRowContext(ctx, "SELECT count(*) FROM records WHERE source=?", s.ID).Scan(&count) != nil || count != s.Retained {
		return ErrLedger
	}
	if retired && (tx.QueryRowContext(ctx, "SELECT count(*) FROM retired_records WHERE source=?", s.ID).Scan(&count) != nil || count != s.Pruned) {
		return ErrLedger
	}
	return nil
}

func batchRecords(ctx context.Context, tx *sql.Tx, r Receipt) (Batch, error) {
	b := Batch{Version: Version, Source: r.Source, Authorization: r.Authorization, First: r.First, Through: r.Through, Events: []Event{}}
	rows, err := tx.QueryContext(ctx, "SELECT id,sequence,observed,protocol,outcome FROM records WHERE "+receiptScope(ctx, tx, "records", r)+" ORDER BY sequence", r.Source, r.First, r.Through)
	if err != nil {
		return Batch{}, ErrLedger
	}
	defer rows.Close()
	for rows.Next() {
		var e Event
		var stamp string
		if rows.Scan(&e.ID, &e.Sequence, &stamp, &e.Protocol, &e.Outcome) != nil {
			return Batch{}, ErrLedger
		}
		e.Observed, err = time.Parse(time.RFC3339Nano, stamp)
		if err != nil || !validEvent(e) || len(b.Events) >= maxRecords {
			return Batch{}, ErrLedger
		}
		b.Events = append(b.Events, e)
	}
	if rows.Err() != nil {
		return Batch{}, ErrLedger
	}
	return b, nil
}

func digestMatches(b Batch, want string) bool {
	raw, err := json.Marshal(b)
	if err != nil {
		return false
	}
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:]) == want
}
