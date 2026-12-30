package regional

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"math"
	"regexp"
	"time"
)

type ReviewActor struct {
	Operator string `json:"operator_id"`
	Revision int    `json:"account_revision"`
	Policy   string `json:"policy_sha256"`
}

type ReviewReceipt struct {
	ReviewID    string               `json:"review_id"`
	Sequence    int64                `json:"sequence"`
	AcceptedAt  int64                `json:"accepted_at"`
	Actor       ReviewActor          `json:"actor"`
	InputSHA256 string               `json:"input_sha256"`
	TrustSHA256 string               `json:"trust_sha256"`
	Previous    string               `json:"previous"`
	Head        string               `json:"head"`
	Report      TakeoverReviewReport `json:"report"`
}

type ReviewCheckpoint struct {
	ReviewIdentity
	Sequence int64  `json:"sequence"`
	Head     string `json:"head"`
}

type reviewEntry struct {
	Receipt ReviewReceipt  `json:"receipt"`
	Input   TakeoverReview `json:"input"`
	Trust   TakeoverTrust  `json:"trust"`
}

type ReviewAuthority struct {
	config ReviewConfig
	db     *sql.DB
	reader *sql.DB
	key    []byte
}

var reviewActorID = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

var reviewSchema = []string{
	`CREATE TABLE regional_review_meta(id INTEGER PRIMARY KEY CHECK(id=1), identity TEXT NOT NULL, layout TEXT NOT NULL, sequence BIGINT NOT NULL CHECK(sequence>=0), head TEXT NOT NULL)`,
	`CREATE TABLE regional_review_entries(sequence BIGINT PRIMARY KEY CHECK(sequence>0), review_id TEXT NOT NULL UNIQUE, entry TEXT NOT NULL)`,
}

func reviewJSON(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

func (a *ReviewAuthority) mac(domain string, value any) string {
	m := hmac.New(sha256.New, a.key)
	m.Write([]byte("sahara-regional-review-v1/" + domain + "\x00" + reviewJSON(a.config.ReviewIdentity) + "\x00"))
	m.Write([]byte(reviewJSON(value)))
	return hex.EncodeToString(m.Sum(nil))
}

func (a *ReviewAuthority) begin(ctx context.Context, read bool) (*sql.Tx, error) {
	if read {
		return (&Ledger{db: a.reader, backend: a.config.Backend}).begin(ctx, true)
	}
	return (&Ledger{db: a.db, backend: a.config.Backend}).begin(ctx, read)
}

// Inspect the dedicated namespace before initialization and on every review.
// PostgreSQL's information_schema alone omits potentially active objects.
func (a *ReviewAuthority) objects(ctx context.Context, tx *sql.Tx) (int, error) {
	query := `SELECT type,name FROM sqlite_schema WHERE name NOT GLOB 'sqlite_*' ORDER BY type,name`
	if a.config.Backend == Postgres {
		var invalid bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=current_schema() AND (
 c.relkind NOT IN ('r','i') OR (c.relkind='r' AND (c.relpersistence<>'p' OR c.relrowsecurity OR c.relforcerowsecurity)) OR
 (c.relkind='i' AND c.relname NOT IN ('regional_review_meta_pkey','regional_review_entries_pkey','regional_review_entries_review_id_key')))
 UNION ALL SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace WHERE n.nspname=current_schema()
 UNION ALL SELECT 1 FROM pg_trigger t JOIN pg_class c ON c.oid=t.tgrelid JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=current_schema() AND NOT t.tgisinternal)`).Scan(&invalid); err != nil || invalid {
			return 0, ErrReviewAuthority
		}
		query = `SELECT 'table',c.relname FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=current_schema() AND c.relkind='r' ORDER BY c.relname`
	}
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return 0, ErrReviewAuthority
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var kind, name string
		if rows.Scan(&kind, &name) != nil || kind != "table" || name != "regional_review_meta" && name != "regional_review_entries" {
			return 0, ErrReviewAuthority
		}
		count++
	}
	if rows.Err() != nil || count != 0 && count != 2 {
		return 0, ErrReviewAuthority
	}
	return count, nil
}

// OpenReviewAuthority only initializes when explicitly requested by a local
// custodian. Existing data always has to verify with the configured identity.
func OpenReviewAuthority(ctx context.Context, c ReviewConfig, key []byte, initialize bool) (*ReviewAuthority, error) {
	if len(key) < 32 {
		return nil, ErrReviewAuthority
	}
	db, err := c.connect(ctx, initialize, false)
	if err != nil {
		return nil, ErrReviewAuthority
	}
	a := &ReviewAuthority{config: c, db: db, reader: db, key: append([]byte(nil), key...)}
	if c.Backend == SQLite {
		a.reader, err = c.connect(ctx, false, true)
		if err != nil {
			db.Close()
			return nil, ErrReviewAuthority
		}
	}
	if err := a.open(ctx, initialize); err != nil {
		a.Close()
		return nil, ErrReviewAuthority
	}
	return a, nil
}

func (a *ReviewAuthority) open(ctx context.Context, initialize bool) error {
	// Normal service startup proves the writer can enter its transaction.
	// Independent recovery verification uses VerifyReviewAuthority instead.
	tx, err := a.begin(ctx, false)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	count, err := a.objects(ctx, tx)
	if err != nil {
		return err
	}
	if count == 0 {
		if !initialize {
			return ErrReviewAuthority
		}
		for _, q := range reviewSchema {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		layout, err := schemaDigest(ctx, tx, a.config.Backend)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO regional_review_meta VALUES(1,$1,$2,0,$3)`, reviewJSON(a.config.ReviewIdentity), layout, a.mac("genesis", layout)); err != nil {
			return err
		}
	}
	if err := a.lockMeta(ctx, tx); err != nil {
		return err
	}
	if _, _, err := a.check(ctx, tx, ""); err != nil {
		return err
	}
	return tx.Commit()
}

func (a *ReviewAuthority) lockMeta(ctx context.Context, tx *sql.Tx) error {
	// SQLite acquired its immediate transaction in begin. PostgreSQL locks
	// the singleton without running any mutation or trigger before inspection.
	if a.config.Backend == Postgres {
		var canWrite bool
		if err := tx.QueryRowContext(ctx, `SELECT has_table_privilege('regional_review_meta','UPDATE') AND has_table_privilege('regional_review_entries','INSERT')`).Scan(&canWrite); err != nil || !canWrite {
			return ErrReviewAuthority
		}
		var row int
		if err := tx.QueryRowContext(ctx, `SELECT id FROM regional_review_meta WHERE id=1 FOR UPDATE`).Scan(&row); err != nil || row != 1 {
			return ErrReviewAuthority
		}
	}
	return nil
}

func (a *ReviewAuthority) Close() error {
	if a.reader != a.db {
		_ = a.reader.Close()
	}
	return a.db.Close()
}

// VerifyReviewAuthority only opens a read-only verification connection. An
// externally retained checkpoint can distinguish a coherent older restore.
func VerifyReviewAuthority(ctx context.Context, c ReviewConfig, key []byte, expected string) (ReviewCheckpoint, error) {
	if len(key) < 32 {
		return ReviewCheckpoint{}, ErrReviewAuthority
	}
	db, err := c.connect(ctx, false, true)
	if err != nil {
		return ReviewCheckpoint{}, ErrReviewAuthority
	}
	defer db.Close()
	a := &ReviewAuthority{config: c, db: db, reader: db, key: append([]byte(nil), key...)}
	checkpoint, err := a.Checkpoint(ctx)
	if err != nil || expected != "" && checkpoint.Head != expected {
		return ReviewCheckpoint{}, ErrReviewAuthority
	}
	return checkpoint, nil
}

func (a *ReviewAuthority) check(ctx context.Context, tx *sql.Tx, id string, prefixes ...ReviewCheckpoint) (ReviewCheckpoint, *ReviewReceipt, error) {
	var zero ReviewCheckpoint
	if count, err := a.objects(ctx, tx); err != nil || count != 2 {
		return zero, nil, ErrReviewAuthority
	}
	var identity, layout, head string
	var sequence int64
	if tx.QueryRowContext(ctx, `SELECT identity,layout,sequence,head FROM regional_review_meta WHERE id=1`).Scan(&identity, &layout, &sequence, &head) != nil || identity != reviewJSON(a.config.ReviewIdentity) || sequence < 0 || !nonzeroSHA(head) {
		return zero, nil, ErrReviewAuthority
	}
	if actual, err := schemaDigest(ctx, tx, a.config.Backend); err != nil || layout != actual {
		return zero, nil, ErrReviewAuthority
	}
	expected := make(map[int64]string, len(prefixes))
	for _, prefix := range prefixes {
		if prefix.ReviewIdentity != a.config.ReviewIdentity || prefix.Sequence < 0 || prefix.Sequence > sequence || !nonzeroSHA(prefix.Head) {
			return zero, nil, ErrReviewAuthority
		}
		if prior, exists := expected[prefix.Sequence]; exists && prior != prefix.Head {
			return zero, nil, ErrReviewAuthority
		}
		expected[prefix.Sequence] = prefix.Head
	}
	previous := a.mac("genesis", layout)
	if pinned, exists := expected[0]; exists && !hmac.Equal([]byte(previous), []byte(pinned)) {
		return zero, nil, ErrReviewAuthority
	}
	rows, err := tx.QueryContext(ctx, `SELECT sequence,review_id,entry FROM regional_review_entries ORDER BY sequence`)
	if err != nil {
		return zero, nil, ErrReviewAuthority
	}
	defer rows.Close()
	var n int64
	var selected *ReviewReceipt
	for rows.Next() {
		var rowSeq int64
		var rowID, data string
		var entry reviewEntry
		if rows.Scan(&rowSeq, &rowID, &data) != nil || len(data) > 1<<20 || json.Unmarshal([]byte(data), &entry) != nil || reviewJSON(entry) != data || n == math.MaxInt64 {
			return zero, nil, ErrReviewAuthority
		}
		n++
		r := entry.Receipt
		if rowSeq != n || rowSeq != r.Sequence || rowID != r.ReviewID || r.Previous != previous || !a.verifyEntry(entry) {
			return zero, nil, ErrReviewAuthority
		}
		previous = r.Head
		if pinned, exists := expected[n]; exists && !hmac.Equal([]byte(previous), []byte(pinned)) {
			return zero, nil, ErrReviewAuthority
		}
		if id == rowID {
			selected = &r
		}
	}
	if rows.Err() != nil || sequence != n || !hmac.Equal([]byte(previous), []byte(head)) {
		return zero, nil, ErrReviewAuthority
	}
	return ReviewCheckpoint{ReviewIdentity: a.config.ReviewIdentity, Sequence: n, Head: head}, selected, nil
}

func (a *ReviewAuthority) verifyEntry(entry reviewEntry) bool {
	r := entry.Receipt
	entry.Receipt.Head = ""
	if r.AcceptedAt <= 0 || !validID(r.ReviewID) || !reviewActorID.MatchString(r.Actor.Operator) || r.Actor.Revision <= 0 || !nonzeroSHA(r.Actor.Policy) ||
		!hmac.Equal([]byte(r.Head), []byte(a.mac("receipt", entry))) || editHash(entry.Input) != r.InputSHA256 || editHash(entry.Trust) != r.TrustSHA256 || entry.Trust.ReviewID != r.ReviewID {
		return false
	}
	report, err := VerifyTakeoverReview(entry.Input, entry.Trust, time.Unix(r.AcceptedAt, 0).UTC())
	return err == nil && report.ReviewReady && !report.FieldAuthorized && report.Cut != nil && report.Cut.Control.Scope == a.config.Scope && reviewJSON(report) == reviewJSON(r.Report)
}

// Checkpoint also proves that each independently confirmed prefix is present
// in the same verified snapshot. The current journal may have advanced.
func (a *ReviewAuthority) Checkpoint(ctx context.Context, prefixes ...ReviewCheckpoint) (ReviewCheckpoint, error) {
	tx, err := a.begin(ctx, true)
	if err != nil {
		return ReviewCheckpoint{}, ErrReviewAuthority
	}
	defer tx.Rollback()
	result, _, err := a.check(ctx, tx, "", prefixes...)
	return result, err
}

func (a *ReviewAuthority) Read(ctx context.Context, id string, prefixes ...ReviewCheckpoint) (ReviewReceipt, error) {
	if !validID(id) {
		return ReviewReceipt{}, ErrReviewMissing
	}
	tx, err := a.begin(ctx, true)
	if err != nil {
		return ReviewReceipt{}, ErrReviewAuthority
	}
	defer tx.Rollback()
	_, receipt, err := a.check(ctx, tx, id, prefixes...)
	if err != nil {
		return ReviewReceipt{}, err
	}
	if receipt == nil {
		return ReviewReceipt{}, ErrReviewMissing
	}
	return *receipt, nil
}

// Record acknowledges only verified historical review evidence. The unique
// review ID and content fingerprint give retries their original receipt.
// The authorization callback runs under the authority write lock, just before
// the durable mutation, using a current operator and policy grant.
func (a *ReviewAuthority) Record(ctx context.Context, id string, input TakeoverReview, actor ReviewActor, authorize func(time.Time) error, prefixes ...ReviewCheckpoint) (ReviewReceipt, error) {
	var zero ReviewReceipt
	if !validID(id) || !reviewActorID.MatchString(actor.Operator) || actor.Revision <= 0 || !nonzeroSHA(actor.Policy) || authorize == nil {
		return zero, ErrReviewDenied
	}
	tx, err := a.begin(ctx, false)
	if err != nil {
		return zero, ErrReviewAuthority
	}
	defer tx.Rollback()
	if err := a.lockMeta(ctx, tx); err != nil {
		return zero, err
	}
	checkpoint, old, err := a.check(ctx, tx, id, prefixes...)
	if err != nil {
		return zero, err
	}
	inputDigest := editHash(input)
	now := time.Now().UTC()
	if err := authorize(now); err != nil {
		return zero, err
	}
	if old != nil {
		if old.InputSHA256 != inputDigest {
			return zero, ErrConflict
		}
		return *old, nil
	}
	trust, err := a.config.trust(id)
	if err != nil || checkpoint.Sequence == math.MaxInt64 {
		return zero, ErrReviewDenied
	}
	report, err := VerifyTakeoverReview(input, trust, now)
	if err != nil || !report.ReviewReady || report.FieldAuthorized || report.Cut == nil || report.Cut.Control.Scope != a.config.Scope {
		return zero, ErrReviewDenied
	}
	entry := reviewEntry{Receipt: ReviewReceipt{ReviewID: id, Sequence: checkpoint.Sequence + 1, AcceptedAt: now.Unix(), Actor: actor,
		InputSHA256: inputDigest, TrustSHA256: editHash(trust), Previous: checkpoint.Head, Report: report}, Input: input, Trust: trust}
	entry.Receipt.Head = a.mac("receipt", entry)
	if _, err := tx.ExecContext(ctx, `INSERT INTO regional_review_entries VALUES($1,$2,$3)`, entry.Receipt.Sequence, id, reviewJSON(entry)); err != nil {
		return zero, ErrReviewAuthority
	}
	result, err := tx.ExecContext(ctx, `UPDATE regional_review_meta SET sequence=$1,head=$2 WHERE id=1 AND sequence=$3 AND head=$4`, entry.Receipt.Sequence, entry.Receipt.Head, checkpoint.Sequence, checkpoint.Head)
	if err != nil {
		return zero, ErrReviewAuthority
	}
	if count, err := result.RowsAffected(); err != nil || count != 1 {
		return zero, ErrReviewAuthority
	}
	if err := authorize(time.Now().UTC()); err != nil {
		return zero, err
	}
	if time.Now().Unix() >= report.ValidUntil {
		return zero, ErrReviewDenied
	}
	if err := tx.Commit(); err != nil {
		return zero, ErrReviewAuthority
	}
	return entry.Receipt, nil
}
