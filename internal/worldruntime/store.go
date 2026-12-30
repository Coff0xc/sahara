package worldruntime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	"github.com/Coff0xc/sahara/internal/world"
	_ "modernc.org/sqlite"
)

const (
	DatabaseName  = "resource-runtime.db"
	LockName      = "controller.lock"
	applicationID = 0x53485254 // SHRT
	maxEvents     = 20000
)

func EpochLockName(epoch int64) string { return fmt.Sprintf("controller-epoch-%d.lock", epoch) }

var runtimeTables = map[string]string{
	"runtime_meta":         `CREATE TABLE runtime_meta (id INTEGER PRIMARY KEY CHECK(id=1), epoch INTEGER NOT NULL CHECK(epoch>=0))`,
	"runtime_plans":        `CREATE TABLE runtime_plans (generation INTEGER PRIMARY KEY CHECK(generation>0), sha TEXT NOT NULL, document TEXT NOT NULL, applied_at_ms INTEGER NOT NULL)`,
	"runtime_identities":   `CREATE TABLE runtime_identities (instance_id TEXT PRIMARY KEY, resource_id TEXT NOT NULL, world_id TEXT NOT NULL UNIQUE, genesis_sha TEXT NOT NULL)`,
	"runtime_observations": `CREATE TABLE runtime_observations (instance_id TEXT PRIMARY KEY REFERENCES runtime_identities(instance_id), document TEXT NOT NULL)`,
	"runtime_events":       `CREATE TABLE runtime_events (sequence INTEGER PRIMARY KEY CHECK(sequence>0), instance_id TEXT NOT NULL REFERENCES runtime_identities(instance_id), document TEXT NOT NULL)`,
	"runtime_watermarks":   `CREATE TABLE runtime_watermarks (instance_id TEXT PRIMARY KEY REFERENCES runtime_identities(instance_id), revision INTEGER NOT NULL CHECK(revision>=0), state_sha TEXT NOT NULL, head_sha TEXT NOT NULL)`,
}

const runtimeEventsIndex = `CREATE INDEX runtime_events_instance ON runtime_events(instance_id,sequence DESC)`

type Store struct{ db *sql.DB }

type Observation struct {
	InstanceID    string                    `json:"instance_id"`
	ResourceID    string                    `json:"resource_id"`
	WorldID       string                    `json:"world_id"`
	GenesisSHA256 string                    `json:"genesis_sha256"`
	Generation    int64                     `json:"generation"`
	Epoch         int64                     `json:"controller_epoch"`
	Phase         string                    `json:"phase"`
	Reason        string                    `json:"reason"`
	Address       string                    `json:"address,omitempty"`
	Verification  *world.LedgerVerification `json:"verification,omitempty"`
	ObservedAtMS  int64                     `json:"observed_unix_ms"`
	Sequence      int64                     `json:"sequence"`
}

type Status struct {
	Version      int           `json:"version"`
	Plan         *PreparedPlan `json:"desired_plan,omitempty"`
	Epoch        int64         `json:"controller_epoch"`
	LastObserved []Observation `json:"last_observed"`
	Watermarks   []Watermark   `json:"world_watermarks"`
}

type Watermark struct {
	InstanceID   string                   `json:"instance_id"`
	Verification world.LedgerVerification `json:"verification"`
}

func openDB(path string) (*sql.DB, error) {
	return connectDB(path, url.Values{"mode": {"rw"}, "_pragma": {"busy_timeout(5000)", "synchronous(FULL)", "foreign_keys(1)", "trusted_schema(OFF)"}, "_txlock": {"immediate"}})
}

func connectDB(path string, options url.Values) (*sql.DB, error) {
	dsn, err := sqliteutil.DSN(path, options)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// Init creates only an entirely new private runtime root; existing paths are
// refused before any SQLite file or marker is written.
func Init(ctx context.Context, root string) error {
	if !filepath.IsAbs(root) || privatefile.CheckDirectory(filepath.Dir(root)) != nil {
		return errors.New("runtime root requires an absolute path under an existing private directory")
	}
	if err := privatefile.Mkdir(root); err != nil {
		return errors.New("runtime root must be new")
	}
	if err := privatefile.Mkdir(filepath.Join(root, "worlds")); err != nil {
		return err
	}
	if err := privatefile.WriteExclusive(filepath.Join(root, LockName), []byte("sahara-local-runtime-v1\n")); err != nil {
		return err
	}
	path := filepath.Join(root, DatabaseName)
	if err := privatefile.WriteExclusive(path, nil); err != nil {
		return err
	}
	db, err := openDB(path)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, name := range []string{"runtime_meta", "runtime_plans", "runtime_identities", "runtime_observations", "runtime_events", "runtime_watermarks"} {
		if _, err := tx.ExecContext(ctx, runtimeTables[name]); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, runtimeEventsIndex); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO runtime_meta VALUES(1,0)"); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA application_id=%d", applicationID)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "PRAGMA user_version=1"); err != nil {
		return err
	}
	return tx.Commit()
}

func Open(ctx context.Context, root string) (*Store, error) {
	return openRegistry(ctx, root, openDB)
}

func openRegistry(ctx context.Context, root string, connect func(string) (*sql.DB, error)) (*Store, error) {
	if !filepath.IsAbs(root) || privatefile.CheckDirectory(root) != nil || privatefile.CheckDirectory(filepath.Join(root, "worlds")) != nil {
		return nil, errors.New("runtime root is absent or not private")
	}
	if _, err := privatefile.StatRegular(filepath.Join(root, LockName)); err != nil {
		return nil, errors.New("runtime controller marker is absent or not private")
	}
	path := filepath.Join(root, DatabaseName)
	if _, err := privatefile.StatRegular(path); err != nil {
		return nil, errors.New("runtime registry is absent or not private")
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := privatefile.StatRegular(path + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("runtime registry companion is not private")
		}
	}
	db, err := connect(path)
	if err != nil {
		return nil, err
	}
	store := &Store{db}
	if err := store.checkLayout(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return store, nil
}

func (store *Store) Close() error { return store.db.Close() }

func (store *Store) checkLayout(ctx context.Context) error {
	var id, version, epoch, count int
	if store.db.QueryRowContext(ctx, "PRAGMA application_id").Scan(&id) != nil || id != applicationID || store.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version) != nil || version != 1 {
		return ErrRuntime
	}
	rows, err := store.db.QueryContext(ctx, "SELECT type,name,sql FROM sqlite_master WHERE type!='index' OR sql IS NOT NULL")
	if err != nil {
		return err
	}
	seen := map[string]string{}
	indexSeen := false
	for rows.Next() {
		var kind, name, definition string
		if err := rows.Scan(&kind, &name, &definition); err != nil {
			_ = rows.Close()
			return ErrRuntime
		}
		if kind == "index" && name == "runtime_events_instance" && definition == runtimeEventsIndex && !indexSeen {
			indexSeen = true
			continue
		}
		if kind != "table" {
			_ = rows.Close()
			return ErrRuntime
		}
		seen[name] = definition
	}
	rowErr := rows.Err()
	_ = rows.Close()
	if rowErr != nil || !indexSeen || !reflect.DeepEqual(seen, runtimeTables) || store.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM runtime_meta").Scan(&count) != nil || count != 1 || store.db.QueryRowContext(ctx, "SELECT epoch FROM runtime_meta WHERE id=1").Scan(&epoch) != nil || epoch < 0 {
		return ErrRuntime
	}
	return nil
}

type queryRow interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func currentPlan(ctx context.Context, reader queryRow) (*PreparedPlan, error) {
	var generation int64
	var digest, document string
	err := reader.QueryRowContext(ctx, "SELECT generation,sha,document FROM runtime_plans ORDER BY generation DESC LIMIT 1").Scan(&generation, &digest, &document)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	plan, err := DecodePlan([]byte(document))
	if err != nil || plan.Generation != generation {
		return nil, ErrRuntime
	}
	prepared, err := Prepare(plan)
	raw, _ := json.Marshal(prepared.Plan)
	if err != nil || prepared.SHA256 != digest || string(raw) != document {
		return nil, ErrRuntime
	}
	return &prepared, nil
}

func (store *Store) CurrentPlan(ctx context.Context) (*PreparedPlan, error) {
	return currentPlan(ctx, store.db)
}

func (store *Store) Apply(ctx context.Context, prepared PreparedPlan, approved string, now time.Time) (bool, error) {
	canonical, err := Prepare(prepared.Plan)
	if err != nil || canonical.SHA256 != approved || prepared.SHA256 != approved || canonical.Plan.ExpiresUnix <= now.Unix() || !time.Unix(canonical.Plan.ExpiresUnix, 0).Before(now.Add(MaxLease+time.Second)) {
		return false, errors.New("runtime plan approval or lease is invalid")
	}
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	previous, err := currentPlan(ctx, tx)
	if err != nil {
		return false, err
	}
	var generation int64
	if previous != nil {
		generation = previous.Plan.Generation
		if canonical.Plan.Generation == generation && canonical.SHA256 == previous.SHA256 {
			return false, nil
		}
	}
	if canonical.Plan.Generation != generation+1 {
		return false, ErrPlanConflict
	}
	for _, row := range canonical.Plan.Instances {
		var resource, worldID, genesis string
		err := tx.QueryRowContext(ctx, "SELECT resource_id,world_id,genesis_sha FROM runtime_identities WHERE instance_id=?", row.ID).Scan(&resource, &worldID, &genesis)
		if err == nil {
			if resource != row.ResourceID || worldID != row.WorldID || genesis != row.GenesisSHA256 {
				return false, ErrPlanConflict
			}
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
		var existing int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM runtime_identities WHERE world_id=?", row.WorldID).Scan(&existing); err != nil {
			return false, err
		}
		if existing != 0 {
			return false, ErrPlanConflict
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO runtime_identities VALUES(?,?,?,?)", row.ID, row.ResourceID, row.WorldID, row.GenesisSHA256); err != nil {
			return false, err
		}
	}
	raw, _ := json.Marshal(canonical.Plan)
	if _, err := tx.ExecContext(ctx, "INSERT INTO runtime_plans VALUES(?,?,?,?)", canonical.Plan.Generation, approved, string(raw), now.UnixMilli()); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// BeginEpoch is used only after acquiring the independent OS controller lock.
// The persisted epoch additionally fences stale observations after restart.
func (store *Store) BeginEpoch(ctx context.Context) (int64, error) {
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var epoch int64
	if err := tx.QueryRowContext(ctx, "SELECT epoch FROM runtime_meta WHERE id=1").Scan(&epoch); err != nil || epoch < 0 || epoch >= 1_000_000_000 {
		return 0, ErrRuntime
	}
	epoch++
	if _, err := tx.ExecContext(ctx, "UPDATE runtime_meta SET epoch=? WHERE id=1", epoch); err != nil {
		return 0, err
	}
	return epoch, tx.Commit()
}

func (store *Store) ControllerEpoch(ctx context.Context) (int64, error) {
	var epoch int64
	err := store.db.QueryRowContext(ctx, "SELECT epoch FROM runtime_meta WHERE id=1").Scan(&epoch)
	return epoch, err
}

func readWatermark(ctx context.Context, reader queryRow, id string) (*world.LedgerVerification, error) {
	var proof world.LedgerVerification
	err := reader.QueryRowContext(ctx, `SELECT i.world_id,i.genesis_sha,w.revision,w.state_sha,w.head_sha FROM runtime_watermarks w JOIN runtime_identities i ON i.instance_id=w.instance_id WHERE w.instance_id=?`, id).
		Scan(&proof.WorldID, &proof.GenesisSHA256, &proof.Revision, &proof.StateSHA256, &proof.HeadSHA256)
	var sequence int64
	var document string
	historyErr := reader.QueryRowContext(ctx, `SELECT sequence,document FROM runtime_events WHERE instance_id=? AND json_type(document,'$.verification')='object' ORDER BY sequence DESC LIMIT 1`, id).Scan(&sequence, &document)
	if errors.Is(err, sql.ErrNoRows) && errors.Is(historyErr, sql.ErrNoRows) {
		return nil, nil
	}
	proof.Events = proof.Revision
	var event Observation
	if err != nil || historyErr != nil || strictJSON([]byte(document), &event) != nil || !validObservation(event) || event.InstanceID != id || event.Sequence != sequence || event.Verification == nil || *event.Verification != proof {
		return nil, ErrRuntime
	}
	return &proof, nil
}

func (store *Store) Watermark(ctx context.Context, id string) (*world.LedgerVerification, error) {
	tx, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	return readWatermark(ctx, tx, id)
}

// Admit examines the plan, epoch and latest observation together in one
// SQLite read snapshot. A not-yet-published listener may only answer the
// verification probe. All other new requests need an observed ready state.
// Domain transactions admitted before a later plan change remain governed
// by their own authoritative database, rather than a cross-database lock.
func (store *Store) Admit(ctx context.Context, epoch, generation int64, id string, probe bool, now time.Time) error {
	var actualEpoch, actualGeneration, sequence int64
	var digest, document, observation, event string
	var revision sql.NullInt64
	var stateSHA, headSHA sql.NullString
	err := store.db.QueryRowContext(ctx, `SELECT m.epoch,p.generation,p.sha,p.document,o.document,e.sequence,e.document,w.revision,w.state_sha,w.head_sha
FROM runtime_meta m JOIN runtime_plans p ON p.generation=(SELECT MAX(generation) FROM runtime_plans)
JOIN runtime_observations o ON o.instance_id=? JOIN runtime_events e ON e.sequence=(SELECT MAX(sequence) FROM runtime_events WHERE instance_id=o.instance_id)
LEFT JOIN runtime_watermarks w ON w.instance_id=o.instance_id
WHERE m.id=1`, id).Scan(&actualEpoch, &actualGeneration, &digest, &document, &observation, &sequence, &event, &revision, &stateSHA, &headSHA)
	if err != nil || actualEpoch != epoch || actualGeneration != generation {
		return ErrControllerFenced
	}
	plan, err := DecodePlan([]byte(document))
	if err != nil || plan.Generation != generation || plan.ExpiresUnix <= now.Unix() || !Selection(plan)[id] {
		return ErrPlanConflict
	}
	prepared, err := Prepare(plan)
	if err != nil || prepared.SHA256 != digest {
		return ErrRuntime
	}
	var seen Observation
	if strictJSON([]byte(observation), &seen) != nil || !validObservation(seen) || !observationMatchesEvent(seen, sequence, event) || seen.InstanceID != id || seen.Generation != generation || seen.Epoch != epoch {
		return ErrRuntime
	}
	if seen.Phase == "ready" && revision.Valid && stateSHA.Valid && headSHA.Valid && seen.Verification.Revision == revision.Int64 && seen.Verification.StateSHA256 == stateSHA.String {
		fresh := now.UnixMilli() >= seen.ObservedAtMS && now.Sub(time.UnixMilli(seen.ObservedAtMS)) <= FreshnessLimit
		if seen.Verification.HeadSHA256 == headSHA.String && (probe || fresh) {
			return nil
		}
	}
	if probe && seen.Phase == "starting" {
		return nil
	}
	return ErrPlanConflict
}

func validObservation(value Observation) bool {
	if !validID(value.InstanceID) || !validID(value.ResourceID) || !validID(value.WorldID) || !validHash(value.GenesisSHA256) || value.Generation < 1 || value.Epoch < 1 || value.ObservedAtMS < 1 || !validID(value.Reason) {
		return false
	}
	switch value.Phase {
	case "ready":
		address, err := netip.ParseAddrPort(value.Address)
		return err == nil && address.Addr() == netip.MustParseAddr("127.0.0.1") && address.Port() != 0 && value.Verification != nil && matchesProof(Instance{WorldID: value.WorldID, GenesisSHA256: value.GenesisSHA256}, *value.Verification)
	case "stopped":
		return value.Address == "" && (value.Verification == nil || matchesProof(Instance{WorldID: value.WorldID, GenesisSHA256: value.GenesisSHA256}, *value.Verification))
	case "starting", "waiting_capacity", "failed", "lease_expired":
		return value.Address == "" && value.Verification == nil
	default:
		return false
	}
}

func unchangedObservation(a, b Observation) bool {
	a.ObservedAtMS, b.ObservedAtMS, a.Sequence, b.Sequence = 0, 0, 0, 0
	return reflect.DeepEqual(a, b)
}

func observationMatchesEvent(observed Observation, sequence int64, document string) bool {
	var event Observation
	return strictJSON([]byte(document), &event) == nil && validObservation(event) && sequence == event.Sequence && observed.Sequence == sequence && event.ObservedAtMS <= observed.ObservedAtMS && unchangedObservation(event, observed)
}

// Record commits the actual observation only under the current generation and
// controller epoch. Identical heartbeats update freshness without adding an
// artificial transition; state changes are recorded in the same transaction.
func (store *Store) Record(ctx context.Context, value Observation) error {
	if !validObservation(value) {
		return ErrRuntime
	}
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	plan, err := currentPlan(ctx, tx)
	if err != nil {
		return err
	}
	var epoch int64
	if err := tx.QueryRowContext(ctx, "SELECT epoch FROM runtime_meta WHERE id=1").Scan(&epoch); err != nil {
		return err
	}
	if epoch != value.Epoch {
		return ErrControllerFenced
	}
	if plan == nil || plan.Plan.Generation != value.Generation {
		return ErrPlanConflict
	}
	if value.Phase == "ready" || value.Phase == "starting" {
		if !Selection(plan.Plan)[value.InstanceID] || time.UnixMilli(value.ObservedAtMS).Unix() >= plan.Plan.ExpiresUnix {
			return ErrPlanConflict
		}
	}
	var resource, worldID, genesis string
	if err := tx.QueryRowContext(ctx, "SELECT resource_id,world_id,genesis_sha FROM runtime_identities WHERE instance_id=?", value.InstanceID).Scan(&resource, &worldID, &genesis); err != nil || resource != value.ResourceID || worldID != value.WorldID || genesis != value.GenesisSHA256 {
		return ErrRuntime
	}
	if value.Verification != nil {
		watermark, err := readWatermark(ctx, tx, value.InstanceID)
		if err != nil {
			return err
		}
		proof := value.Verification
		if watermark != nil && (proof.Revision < watermark.Revision || proof.Revision == watermark.Revision && *proof != *watermark) {
			return ErrWorldRollback
		}
		if watermark == nil || proof.Revision > watermark.Revision {
			if _, err := tx.ExecContext(ctx, "INSERT INTO runtime_watermarks VALUES(?,?,?,?) ON CONFLICT(instance_id) DO UPDATE SET revision=excluded.revision,state_sha=excluded.state_sha,head_sha=excluded.head_sha", value.InstanceID, proof.Revision, proof.StateSHA256, proof.HeadSHA256); err != nil {
				return err
			}
		}
	}
	var raw string
	var prior Observation
	err = tx.QueryRowContext(ctx, "SELECT document FROM runtime_observations WHERE instance_id=?", value.InstanceID).Scan(&raw)
	if err == nil {
		if err := strictJSON([]byte(raw), &prior); err != nil || !validObservation(prior) || prior.InstanceID != value.InstanceID || prior.Sequence < 1 {
			return ErrRuntime
		}
		var sequence int64
		var document string
		if err := tx.QueryRowContext(ctx, "SELECT sequence,document FROM runtime_events WHERE instance_id=? ORDER BY sequence DESC LIMIT 1", value.InstanceID).Scan(&sequence, &document); err != nil || !observationMatchesEvent(prior, sequence, document) {
			return ErrRuntime
		}
		if value.ObservedAtMS < prior.ObservedAtMS {
			return ErrRuntime
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	} else {
		var count int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM runtime_events WHERE instance_id=?", value.InstanceID).Scan(&count); err != nil || count != 0 {
			return ErrRuntime
		}
	}
	if unchangedObservation(prior, value) {
		value.Sequence = prior.Sequence
	} else {
		var count int64
		if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(sequence),0),COUNT(*) FROM runtime_events").Scan(&value.Sequence, &count); err != nil || value.Sequence != count || value.Sequence < 0 || value.Sequence >= maxEvents {
			return errors.New("runtime event history limit reached")
		}
		value.Sequence++
		event, _ := json.Marshal(value)
		if _, err := tx.ExecContext(ctx, "INSERT INTO runtime_events VALUES(?,?,?)", value.Sequence, value.InstanceID, string(event)); err != nil {
			return err
		}
	}
	document, _ := json.Marshal(value)
	if _, err := tx.ExecContext(ctx, "INSERT INTO runtime_observations VALUES(?,?) ON CONFLICT(instance_id) DO UPDATE SET document=excluded.document", value.InstanceID, string(document)); err != nil {
		return err
	}
	return tx.Commit()
}

func (store *Store) Status(ctx context.Context) (Status, error) {
	tx, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Status{}, err
	}
	defer tx.Rollback()
	return statusTx(ctx, tx, false)
}

func statusTx(ctx context.Context, tx *sql.Tx, activeOnly bool) (Status, error) {
	result := Status{Version: 1, LastObserved: []Observation{}, Watermarks: []Watermark{}}
	var err error
	result.Plan, err = currentPlan(ctx, tx)
	if err != nil {
		return Status{}, err
	}
	if err := tx.QueryRowContext(ctx, "SELECT epoch FROM runtime_meta WHERE id=1").Scan(&result.Epoch); err != nil {
		return Status{}, err
	}
	// The console only needs the current plan (at most MaxInstances).
	// Retired instances remain available in the paged transition history.
	filter := ""
	if activeOnly {
		filter = " WHERE o.instance_id IN (SELECT json_extract(value,'$.id') FROM json_each((SELECT document FROM runtime_plans ORDER BY generation DESC LIMIT 1),'$.instances'))"
	}
	rows, err := tx.QueryContext(ctx, `SELECT o.instance_id,o.document,e.sequence,e.document FROM runtime_observations o LEFT JOIN runtime_events e ON e.sequence=(SELECT MAX(sequence) FROM runtime_events WHERE instance_id=o.instance_id)`+filter+" ORDER BY o.instance_id")
	if err != nil {
		return Status{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, document string
		var sequence sql.NullInt64
		var event sql.NullString
		var value Observation
		if rows.Scan(&id, &document, &sequence, &event) != nil || strictJSON([]byte(document), &value) != nil || !validObservation(value) || id != value.InstanceID || !sequence.Valid || !event.Valid || !observationMatchesEvent(value, sequence.Int64, event.String) {
			return Status{}, ErrRuntime
		}
		result.LastObserved = append(result.LastObserved, value)
	}
	if err := rows.Err(); err != nil {
		return Status{}, err
	}
	_ = rows.Close()
	var count int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(DISTINCT instance_id) FROM runtime_events o"+filter).Scan(&count); err != nil || count != len(result.LastObserved) {
		return Status{}, ErrRuntime
	}
	for _, value := range result.LastObserved {
		proof, err := readWatermark(ctx, tx, value.InstanceID)
		if err != nil || value.Verification != nil && (proof == nil || *proof != *value.Verification) {
			return Status{}, ErrRuntime
		}
		if proof != nil {
			result.Watermarks = append(result.Watermarks, Watermark{InstanceID: value.InstanceID, Verification: *proof})
		}
	}
	return result, nil
}

func (store *Store) History(ctx context.Context, after int64, limit int) ([]Observation, error) {
	return historyPage(ctx, store.db, after, limit)
}

func historyPage(ctx context.Context, reader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, after int64, limit int) ([]Observation, error) {
	if after < 0 || limit < 1 || limit > 256 {
		return nil, errors.New("runtime history page exceeds bounds")
	}
	rows, err := reader.QueryContext(ctx, "SELECT sequence,instance_id,document FROM runtime_events WHERE sequence>? ORDER BY sequence LIMIT ?", after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Observation{}
	for rows.Next() {
		var seq int64
		var id, document string
		var value Observation
		if rows.Scan(&seq, &id, &document) != nil || strictJSON([]byte(document), &value) != nil || !validObservation(value) || seq != value.Sequence || id != value.InstanceID || seq != after+int64(len(result))+1 {
			return nil, ErrRuntime
		}
		result = append(result, value)
	}
	return result, rows.Err()
}
