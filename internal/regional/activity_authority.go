package regional

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"math"

	"github.com/Coff0xc/sahara/internal/enterprise"
)

const ActivityAuthorityFormat = enterprise.ActivityAuthorityFormat

var ErrActivityAuthority = errors.New("regional activity authority unavailable")

type ActivityIdentity = enterprise.ActivityAuthorityIdentity
type ActivityCheckpoint = enterprise.ActivityCheckpoint
type ActivityChange = enterprise.ActivityChange
type ActivityMigration = enterprise.ActivityMigration
type ActivityState = enterprise.ActivityState

type activityEntry struct {
	Sequence  int64              `json:"sequence"`
	Previous  string             `json:"previous"`
	Head      string             `json:"head"`
	Change    *ActivityChange    `json:"change,omitempty"`
	Migration *ActivityMigration `json:"migration,omitempty"`
}

type activityHistory struct {
	checkpoint  ActivityCheckpoint
	byEvent     map[string]*ActivityState
	operations  map[string]string
	entries     map[string]activityEntryIndex
	changesHash hash.Hash
	migration   *ActivityMigration
}

type activityEntryIndex struct {
	Digest   string
	Sequence int64
	Head     string
}

func newActivityHistory(i ActivityIdentity, genesis string) *activityHistory {
	return &activityHistory{checkpoint: ActivityCheckpoint{ActivityAuthorityIdentity: i, Head: genesis},
		byEvent: make(map[string]*ActivityState), operations: make(map[string]string), entries: make(map[string]activityEntryIndex), changesHash: sha256.New()}
}

func (h *activityHistory) apply(c ActivityChange) error {
	key := c.Key()
	if key == "" {
		return enterprise.ErrActivityAuthorization
	}
	if _, exists := h.entries[key]; exists {
		return enterprise.ErrActivityConflict
	}
	digest, err := c.SHA256()
	if err != nil {
		return enterprise.ErrActivityAuthorization
	}
	if c.Grant != nil {
		g := *c.Grant
		if !g.Valid() || g.Scope != h.checkpoint.Scope {
			return enterprise.ErrActivityAuthorization
		}
		if _, exists := h.operations[g.Operation]; exists || h.byEvent[g.EventID] != nil {
			return enterprise.ErrActivityConflict
		}
		if len(h.byEvent) >= enterprise.MaxActivityAuthorizations {
			return enterprise.ErrEventLimit
		}
		h.operations[g.Operation] = g.EventID
		h.byEvent[g.EventID] = &ActivityState{Grant: g, Conflicts: []enterprise.ActivityConflict{}}
	} else if c.Accepted != nil {
		r := *c.Accepted
		state := h.byEvent[r.EventID]
		if state == nil || !r.Valid(state.Grant) {
			return enterprise.ErrActivityAuthorization
		}
		if state.Accepted != nil || len(state.Conflicts) != 0 {
			return enterprise.ErrActivityConflict
		}
		state.Accepted = &r
	} else {
		q := *c.Conflict
		state := h.byEvent[q.EventID]
		if state == nil || !q.Valid(state.Grant, state.Accepted) {
			return enterprise.ErrActivityConflict
		}
		if len(state.Conflicts) >= enterprise.MaxActivityConflicts {
			return enterprise.ErrEventLimit
		}
		state.Conflicts = append(state.Conflicts, q)
	}
	h.entries[key] = activityEntryIndex{Digest: digest, Sequence: h.checkpoint.Sequence + 1}
	return json.NewEncoder(h.changesHash).Encode(c)
}

// The activity authority uses the regional dialect and dedicated namespace
// but none of the shadow visitor session, response or outbox tables. DB
// connections are owned by the configured caller, including their lifetime.
type ActivityAuthority struct {
	identity ActivityIdentity
	db       *sql.DB
	reader   *sql.DB
	key      []byte
}

var activitySchema = []string{
	`CREATE TABLE regional_activity_meta(id INTEGER PRIMARY KEY CHECK(id=1),identity TEXT NOT NULL,layout TEXT NOT NULL,sequence BIGINT NOT NULL CHECK(sequence>=0),head TEXT NOT NULL)`,
	`CREATE TABLE regional_activity_entries(sequence BIGINT PRIMARY KEY CHECK(sequence>0),entry_key TEXT NOT NULL UNIQUE,entry TEXT NOT NULL)`,
}

func (a *ActivityAuthority) mac(domain string, v any) string {
	h := hmac.New(sha256.New, a.key)
	h.Write([]byte("sahara-regional-activity-v1/" + domain + "\x00" + reviewJSON(a.identity) + "\x00"))
	h.Write([]byte(reviewJSON(v)))
	return hex.EncodeToString(h.Sum(nil))
}

func (a *ActivityAuthority) begin(ctx context.Context, read bool) (*sql.Tx, error) {
	db := a.db
	if read {
		db = a.reader
	}
	return (&Ledger{db: db, backend: Backend(a.identity.Backend)}).begin(ctx, read)
}

func (a *ActivityAuthority) objects(ctx context.Context, tx *sql.Tx) (int, error) {
	query := `SELECT type,name FROM sqlite_schema WHERE name NOT GLOB 'sqlite_*' ORDER BY type,name`
	if Backend(a.identity.Backend) == Postgres {
		var invalid bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=current_schema() AND (
 c.relkind NOT IN ('r','i') OR (c.relkind='r' AND (c.relpersistence<>'p' OR c.relrowsecurity OR c.relforcerowsecurity)) OR
 (c.relkind='i' AND c.relname NOT IN ('regional_activity_meta_pkey','regional_activity_entries_pkey','regional_activity_entries_entry_key_key')))
 UNION ALL SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace WHERE n.nspname=current_schema()
 UNION ALL SELECT 1 FROM pg_trigger t JOIN pg_class c ON c.oid=t.tgrelid JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=current_schema() AND NOT t.tgisinternal)`).Scan(&invalid); err != nil || invalid {
			return 0, ErrActivityAuthority
		}
		query = `SELECT 'table',c.relname FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname=current_schema() AND c.relkind='r' ORDER BY c.relname`
	}
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return 0, ErrActivityAuthority
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var kind, name string
		if rows.Scan(&kind, &name) != nil || kind != "table" || name != "regional_activity_meta" && name != "regional_activity_entries" {
			return 0, ErrActivityAuthority
		}
		count++
	}
	if rows.Err() != nil || count != 0 && count != 2 {
		return 0, ErrActivityAuthority
	}
	return count, nil
}

func (a *ActivityAuthority) lock(ctx context.Context, tx *sql.Tx) error {
	if Backend(a.identity.Backend) == Postgres {
		var canWrite bool
		if err := tx.QueryRowContext(ctx, `SELECT has_table_privilege('regional_activity_meta','UPDATE') AND has_table_privilege('regional_activity_entries','INSERT')`).Scan(&canWrite); err != nil || !canWrite {
			return ErrActivityAuthority
		}
		var id int
		if err := tx.QueryRowContext(ctx, `SELECT id FROM regional_activity_meta WHERE id=1 FOR UPDATE`).Scan(&id); err != nil || id != 1 {
			return ErrActivityAuthority
		}
	}
	return nil
}

// openActivityAuthority only initializes a dedicated explicitly selected,
// empty namespace. Normal startup must pass initialize=false.
func openActivityAuthority(ctx context.Context, db, reader *sql.DB, i ActivityIdentity, key []byte, initialize bool) (*ActivityAuthority, error) {
	if db == nil || reader == nil || !i.Valid() || len(key) < 32 {
		return nil, ErrActivityAuthority
	}
	a := &ActivityAuthority{identity: i, db: db, reader: reader, key: append([]byte(nil), key...)}
	tx, err := a.begin(ctx, false)
	if err != nil {
		return nil, ErrActivityAuthority
	}
	defer tx.Rollback()
	count, err := a.objects(ctx, tx)
	if err != nil {
		return nil, err
	}
	if count == 0 {
		if !initialize {
			return nil, ErrActivityAuthority
		}
		for _, stmt := range activitySchema {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return nil, ErrActivityAuthority
			}
		}
		layout, err := schemaDigest(ctx, tx, Backend(i.Backend))
		if err != nil {
			return nil, ErrActivityAuthority
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO regional_activity_meta VALUES(1,$1,$2,0,$3)`, reviewJSON(i), layout, a.mac("genesis", layout)); err != nil {
			return nil, ErrActivityAuthority
		}
	}
	if err = a.lock(ctx, tx); err != nil {
		return nil, err
	}
	if _, err = a.check(ctx, tx); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, ErrActivityAuthority
	}
	return a, nil
}

func (a *ActivityAuthority) check(ctx context.Context, tx *sql.Tx, prefixes ...ActivityCheckpoint) (*activityHistory, error) {
	if count, err := a.objects(ctx, tx); err != nil || count != 2 {
		return nil, ErrActivityAuthority
	}
	var identity, layout, head string
	var sequence int64
	if tx.QueryRowContext(ctx, `SELECT identity,layout,sequence,head FROM regional_activity_meta WHERE id=1`).Scan(&identity, &layout, &sequence, &head) != nil || identity != reviewJSON(a.identity) || sequence < 0 || !nonzeroSHA(head) {
		return nil, ErrActivityAuthority
	}
	if actual, err := schemaDigest(ctx, tx, Backend(a.identity.Backend)); err != nil || actual != layout {
		return nil, ErrActivityAuthority
	}
	expected := make(map[int64]string, len(prefixes))
	for _, p := range prefixes {
		if !p.Valid() || p.ActivityAuthorityIdentity != a.identity || p.Sequence > sequence {
			return nil, ErrActivityAuthority
		}
		if old, ok := expected[p.Sequence]; ok && old != p.Head {
			return nil, ErrActivityAuthority
		}
		expected[p.Sequence] = p.Head
	}
	h := newActivityHistory(a.identity, a.mac("genesis", layout))
	if pinned, exists := expected[0]; exists && !hmac.Equal([]byte(h.checkpoint.Head), []byte(pinned)) {
		return nil, ErrActivityAuthority
	}
	rows, err := tx.QueryContext(ctx, `SELECT sequence,entry_key,entry FROM regional_activity_entries ORDER BY sequence`)
	if err != nil {
		return nil, ErrActivityAuthority
	}
	defer rows.Close()
	for rows.Next() {
		var seq int64
		var key, data string
		var e activityEntry
		if rows.Scan(&seq, &key, &data) != nil || len(data) > 16<<10 || json.Unmarshal([]byte(data), &e) != nil || reviewJSON(e) != data ||
			h.checkpoint.Sequence == math.MaxInt64 || seq != h.checkpoint.Sequence+1 || seq != e.Sequence || e.Previous != h.checkpoint.Head {
			return nil, ErrActivityAuthority
		}
		next := e.Head
		e.Head = ""
		if !hmac.Equal([]byte(next), []byte(a.mac("entry", e))) {
			return nil, ErrActivityAuthority
		}
		if e.Change != nil && e.Migration == nil && key == e.Change.Key() {
			if err := h.apply(*e.Change); err != nil {
				return nil, ErrActivityAuthority
			}
			entry := h.entries[key]
			entry.Head = next
			h.entries[key] = entry
		} else if e.Change == nil && e.Migration != nil && key == "migration" && h.migration == nil && e.Migration.SourceSequence > 0 &&
			e.Migration.SourceSequence >= h.checkpoint.Sequence && nonzeroSHA(e.Migration.SourceHead) && e.Migration.ChangesSHA256 == hex.EncodeToString(h.changesHash.Sum(nil)) {
			h.migration = e.Migration
		} else {
			return nil, ErrActivityAuthority
		}
		h.checkpoint.Sequence, h.checkpoint.Head = seq, next
		if pinned, exists := expected[seq]; exists && !hmac.Equal([]byte(next), []byte(pinned)) {
			return nil, ErrActivityAuthority
		}
	}
	if rows.Err() != nil || h.checkpoint.Sequence != sequence || !hmac.Equal([]byte(h.checkpoint.Head), []byte(head)) {
		return nil, ErrActivityAuthority
	}
	return h, nil
}

func (a *ActivityAuthority) append(ctx context.Context, tx *sql.Tx, h *activityHistory, key string, e activityEntry) error {
	if h.checkpoint.Sequence == math.MaxInt64 {
		return enterprise.ErrEventLimit
	}
	e.Sequence, e.Previous = h.checkpoint.Sequence+1, h.checkpoint.Head
	e.Head = a.mac("entry", e)
	data := reviewJSON(e)
	if len(data) > 16<<10 {
		return enterprise.ErrEventLimit
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO regional_activity_entries VALUES($1,$2,$3)`, e.Sequence, key, data); err != nil {
		return ErrActivityAuthority
	}
	result, err := tx.ExecContext(ctx, `UPDATE regional_activity_meta SET sequence=$1,head=$2 WHERE id=1 AND sequence=$3 AND head=$4`, e.Sequence, e.Head, h.checkpoint.Sequence, h.checkpoint.Head)
	if err != nil {
		return ErrActivityAuthority
	}
	if count, err := result.RowsAffected(); err != nil || count != 1 {
		return ErrActivityAuthority
	}
	h.checkpoint.Sequence, h.checkpoint.Head = e.Sequence, e.Head
	if e.Change != nil {
		entry := h.entries[key]
		entry.Head = e.Head
		h.entries[key] = entry
	}
	return nil
}

func (a *ActivityAuthority) Checkpoint(ctx context.Context, prefixes ...ActivityCheckpoint) (ActivityCheckpoint, error) {
	tx, err := a.begin(ctx, true)
	if err != nil {
		return ActivityCheckpoint{}, ErrActivityAuthority
	}
	defer tx.Rollback()
	h, err := a.check(ctx, tx, prefixes...)
	if err != nil {
		return ActivityCheckpoint{}, err
	}
	return h.checkpoint, nil
}

// Read resolves the one operation or event identity within a verified
// snapshot. No historical grant is reconstructed from a current directory.
func (a *ActivityAuthority) Read(ctx context.Context, operation, event string, prefixes ...ActivityCheckpoint) (ActivityState, bool, ActivityAuthorityStatus, error) {
	if (operation == "") == (event == "") || operation != "" && !enterprise.ActivityOperationID(operation) || event != "" && !enterprise.ActivityEventID(event) {
		return ActivityState{}, false, ActivityAuthorityStatus{}, enterprise.ErrEvent
	}
	tx, err := a.begin(ctx, true)
	if err != nil {
		return ActivityState{}, false, ActivityAuthorityStatus{}, ErrActivityAuthority
	}
	defer tx.Rollback()
	h, err := a.check(ctx, tx, prefixes...)
	if err != nil {
		return ActivityState{}, false, ActivityAuthorityStatus{}, err
	}
	if operation != "" {
		event = h.operations[operation]
	}
	state := h.byEvent[event]
	if state == nil {
		return ActivityState{}, false, h.status(), nil
	}
	return *state, true, h.status(), nil
}

// Commit accepts the local writer's already-authorized and identity-fenced
// immutable change. On an ambiguous commit the exact same change can be
// retried, with no second mutation. A caller confirms the returned prefix in
// the independent local control journal before acknowledging externally.
func (a *ActivityAuthority) Commit(ctx context.Context, c ActivityChange, prefixes ...ActivityCheckpoint) (ActivityCheckpoint, error) {
	tx, err := a.begin(ctx, false)
	if err != nil {
		return ActivityCheckpoint{}, ErrActivityAuthority
	}
	defer tx.Rollback()
	if err := a.lock(ctx, tx); err != nil {
		return ActivityCheckpoint{}, err
	}
	h, err := a.check(ctx, tx, prefixes...)
	if err != nil {
		return ActivityCheckpoint{}, err
	}
	if h.migration == nil {
		return ActivityCheckpoint{}, ErrActivityAuthority
	}
	key := c.Key()
	if old, exists := h.entries[key]; exists {
		digest, err := c.SHA256()
		if err != nil || old.Digest != digest {
			return ActivityCheckpoint{}, enterprise.ErrActivityConflict
		}
		return ActivityCheckpoint{ActivityAuthorityIdentity: a.identity, Sequence: old.Sequence, Head: old.Head}, nil
	}
	if err := h.apply(c); err != nil {
		return ActivityCheckpoint{}, err
	}
	if err := a.append(ctx, tx, h, key, activityEntry{Change: &c}); err != nil {
		return ActivityCheckpoint{}, err
	}
	if err := tx.Commit(); err != nil {
		return ActivityCheckpoint{}, ErrActivityAuthority
	}
	return h.checkpoint, nil
}

// ConfirmChange independently rereads the actual committed record and its
// exact sequence between the two control-side checkpoints. An unexplained
// regional advance or an unrelated mutation can never satisfy confirmation.
func (a *ActivityAuthority) ConfirmChange(ctx context.Context, change ActivityChange, previous, next ActivityCheckpoint) (ActivityCheckpoint, error) {
	if !previous.Valid() || !next.Valid() || previous.ActivityAuthorityIdentity != next.ActivityAuthorityIdentity || next.Sequence <= previous.Sequence || next.Sequence-previous.Sequence != 1 {
		return ActivityCheckpoint{}, ErrActivityAuthority
	}
	digest, err := change.SHA256()
	if err != nil {
		return ActivityCheckpoint{}, ErrActivityAuthority
	}
	tx, err := a.begin(ctx, true)
	if err != nil {
		return ActivityCheckpoint{}, ErrActivityAuthority
	}
	defer tx.Rollback()
	h, err := a.check(ctx, tx, previous, next)
	if err != nil {
		return ActivityCheckpoint{}, ErrActivityAuthority
	}
	if entry, found := h.entries[change.Key()]; !found || entry.Digest != digest || entry.Sequence != next.Sequence || entry.Head != next.Head {
		return ActivityCheckpoint{}, ErrActivityAuthority
	}
	return h.checkpoint, nil
}
