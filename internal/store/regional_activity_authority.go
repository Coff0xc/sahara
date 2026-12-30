package store

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"github.com/Coff0xc/sahara/internal/enterprise"
)

var ErrRegionalActivity = errors.New("regional activity confirmation unavailable")
var ErrRegionalActivityChanged = errors.New("regional activity state advanced")

const (
	activityActivated = "regional_activity_activated"
	activityReserved  = "regional_activity_reserved"
	activityConfirmed = "regional_activity_confirmed"
)

// Old binaries also pass through these persistent constraints. A stopped
// migration installs them in the same transaction as its activation proof.
// Only an accepted activity reserves the event namespace shared with v1/SSH.
var regionalActivitySchema = []string{
	`CREATE TABLE regional_activity_pending(id INTEGER PRIMARY KEY CHECK(id=1), intent TEXT NOT NULL)`,
	`CREATE TRIGGER regional_activity_no_legacy BEFORE INSERT ON audit
 WHEN NEW.action IN ('enterprise_activity_authorized','enterprise_activity_accepted','enterprise_activity_quarantined')
 BEGIN SELECT RAISE(ABORT,'regional activity authority required'); END`,
	`CREATE TRIGGER regional_activity_no_interaction BEFORE INSERT ON events
	 WHEN substr(NEW.id,15,1)='7' AND EXISTS(SELECT 1 FROM audit WHERE json_extract(detail,'$.event_id')=NEW.id AND
 (action='enterprise_activity_accepted' OR (action='regional_activity_reserved' AND json_extract(detail,'$.kind')='accepted')))
 BEGIN SELECT RAISE(ABORT,'enterprise activity owns event identity'); END`,
	`CREATE TRIGGER regional_activity_no_ssh BEFORE INSERT ON ssh_lifecycle
	 WHEN substr(NEW.id,15,1)='7' AND EXISTS(SELECT 1 FROM audit WHERE json_extract(detail,'$.event_id')=NEW.id AND
 (action='enterprise_activity_accepted' OR (action='regional_activity_reserved' AND json_extract(detail,'$.kind')='accepted')))
 BEGIN SELECT RAISE(ABORT,'enterprise activity owns event identity'); END`,
}

type regionalActivityCatalog interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func regionalActivityLayout(ctx context.Context, db regionalActivityCatalog) (bool, error) {
	var markers, later int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FILTER(WHERE action=?), COUNT(*) FILTER(WHERE action IN (?,?)) FROM audit`, activityActivated, activityReserved, activityConfirmed).Scan(&markers, &later); err != nil || markers > 1 || markers == 0 && later != 0 {
		return false, ErrRegionalActivity
	}
	expected := map[string]string{
		"regional_activity_pending":        regionalActivitySchema[0],
		"regional_activity_no_legacy":      regionalActivitySchema[1],
		"regional_activity_no_interaction": regionalActivitySchema[2],
		"regional_activity_no_ssh":         regionalActivitySchema[3],
	}
	rows, err := db.QueryContext(ctx, `SELECT name,COALESCE(sql,'') FROM sqlite_schema WHERE name GLOB 'regional_activity_*' ORDER BY name`)
	if err != nil {
		return false, ErrRegionalActivity
	}
	defer rows.Close()
	for rows.Next() {
		var name, ddl string
		if rows.Scan(&name, &ddl) != nil {
			return false, ErrRegionalActivity
		}
		want, ok := expected[name]
		if markers != 1 || !ok || authorityTriggerSQL(want) != authorityTriggerSQL(ddl) {
			return false, ErrRegionalActivity
		}
		delete(expected, name)
	}
	if rows.Err() != nil || markers == 1 && len(expected) != 0 {
		return false, ErrRegionalActivity
	}
	return markers == 1, nil
}

type RegionalActivityActivation struct {
	Checkpoint enterprise.ActivityCheckpoint `json:"checkpoint"`
	Migration  enterprise.ActivityMigration  `json:"migration"`
	Pair       RegionalActivityPairProof     `json:"source_pair,omitzero"`
}

type regionalActivityReservation struct {
	Key          string                        `json:"key"`
	Kind         string                        `json:"kind"`
	EventID      string                        `json:"event_id"`
	Operation    string                        `json:"operation_id"`
	ChangeSHA256 string                        `json:"change_sha256"`
	Previous     enterprise.ActivityCheckpoint `json:"previous"`
}

type RegionalActivityIntent struct {
	regionalActivityReservation
	Change enterprise.ActivityChange `json:"change"`
}

type RegionalActivityFence struct {
	Activation RegionalActivityActivation    `json:"activation"`
	Confirmed  enterprise.ActivityCheckpoint `json:"confirmed"`
	Pending    *RegionalActivityIntent       `json:"pending,omitempty"`
}

func activityDigestValid(value string) bool {
	b, err := hex.DecodeString(value)
	return err == nil && len(b) == 32 && value == hex.EncodeToString(b) && value != strings.Repeat("0", 64)
}

func (r regionalActivityReservation) valid() bool {
	if !enterprise.ActivityOperationID(r.Operation) || !enterprise.ActivityEventID(r.EventID) || !activityDigestValid(r.ChangeSHA256) || !r.Previous.Valid() {
		return false
	}
	switch r.Kind {
	case "grant":
		return r.Key == "grant/"+r.Operation
	case "accepted":
		return r.Key == "accepted/"+r.EventID
	case "conflict":
		digest, ok := strings.CutPrefix(r.Key, "conflict/"+r.EventID+"/")
		return ok && activityDigestValid(digest)
	}
	return false
}

func (i RegionalActivityIntent) valid() bool {
	digest, err := i.Change.SHA256()
	if err != nil || !i.regionalActivityReservation.valid() || i.Key != i.Change.Key() || i.ChangeSHA256 != digest {
		return false
	}
	switch i.Kind {
	case "grant":
		g := i.Change.Grant
		return g != nil && g.Valid() && g.Scope == i.Previous.Scope && g.EventID == i.EventID && g.Operation == i.Operation
	case "accepted":
		r := i.Change.Accepted
		return r != nil && r.EventID == i.EventID && r.Operation == i.Operation && r.Receipt.Event.EventScope == i.Previous.Scope
	case "conflict":
		q := i.Change.Conflict
		return q != nil && q.EventID == i.EventID && q.Binding == i.Previous.Scope.Binding.Key() && q.Lineage == i.Previous.Scope.Lineage
	}
	return false
}

func (a RegionalActivityActivation) valid() bool {
	return a.Checkpoint.Valid() && a.Checkpoint.Sequence > 0 && a.Migration.SourceSequence >= a.Checkpoint.Sequence-1 && a.Migration.SourceSequence > 0 &&
		activityDigestValid(a.Migration.SourceHead) && activityDigestValid(a.Migration.ChangesSHA256) &&
		(a.Pair == (RegionalActivityPairProof{}) || a.Pair.valid() && a.Pair.AuditHead == a.Migration.SourceHead)
}

// The confirmed head and intent digest are independently signed control
// history. The complete pending payload is recoverable only while needed;
// successful confirmation removes it without removing the durable ID fence.
func (s *Store) regionalActivityFence(ctx context.Context, tx *sql.Tx) (*RegionalActivityFence, error) {
	enabled, err := regionalActivityLayout(ctx, tx)
	if err != nil || !enabled {
		return nil, err
	}
	if err := s.verifyActivityAudit(ctx, tx); err != nil {
		return nil, ErrRegionalActivity
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,action,detail FROM audit WHERE action IN (?,?,?) ORDER BY id`, activityActivated, activityReserved, activityConfirmed)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	f := &RegionalActivityFence{}
	var pending *regionalActivityReservation
	var activationID int64
	seen := make(map[string]bool)
	for rows.Next() {
		var id int64
		var action, detail string
		if rows.Scan(&id, &action, &detail) != nil || len(detail) > 16<<10 {
			return nil, ErrRegionalActivity
		}
		switch action {
		case activityActivated:
			var row struct {
				Activation RegionalActivityActivation `json:"activation"`
			}
			if activationID != 0 || json.Unmarshal([]byte(detail), &row) != nil || !row.Activation.valid() || row.Activation.Migration.SourceSequence != id-1 {
				return nil, ErrRegionalActivity
			}
			activationID = id
			f.Activation, f.Confirmed = row.Activation, row.Activation.Checkpoint
		case activityReserved:
			var row regionalActivityReservation
			if activationID == 0 || pending != nil || json.Unmarshal([]byte(detail), &row) != nil || !row.valid() || row.Previous != f.Confirmed || seen[row.Key] {
				return nil, ErrRegionalActivity
			}
			pending = &row
			seen[row.Key] = true
		case activityConfirmed:
			var row struct {
				regionalActivityReservation
				Checkpoint enterprise.ActivityCheckpoint `json:"checkpoint"`
			}
			if pending == nil || json.Unmarshal([]byte(detail), &row) != nil || row.regionalActivityReservation != *pending || !row.Checkpoint.Valid() ||
				row.Checkpoint.ActivityAuthorityIdentity != f.Confirmed.ActivityAuthorityIdentity || row.Checkpoint.Sequence <= f.Confirmed.Sequence || row.Checkpoint.Sequence-f.Confirmed.Sequence != 1 {
				return nil, ErrRegionalActivity
			}
			f.Confirmed, pending = row.Checkpoint, nil
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil || activationID == 0 {
		return nil, ErrRegionalActivity
	}
	var sourceHead string
	if err := tx.QueryRowContext(ctx, `SELECT hash FROM audit WHERE id=?`, activationID-1).Scan(&sourceHead); err != nil || sourceHead != f.Activation.Migration.SourceHead {
		return nil, ErrRegionalActivity
	}
	binding := f.Activation.Checkpoint.Scope.Binding
	if err := requireEnterpriseHome(ctx, tx, binding, false); err != nil {
		return nil, ErrRegionalActivity
	}
	scope, err := enterpriseEventScopeTx(ctx, tx, binding)
	if err != nil || scope != f.Activation.Checkpoint.Scope {
		return nil, ErrRegionalActivity
	}
	var invalid bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM audit WHERE id>? AND action IN ('enterprise_activity_authorized','enterprise_activity_accepted','enterprise_activity_quarantined')) OR
 EXISTS(SELECT 1 FROM audit a WHERE (a.action='enterprise_activity_accepted' OR (a.action='regional_activity_reserved' AND json_extract(a.detail,'$.kind')='accepted')) AND
 (EXISTS(SELECT 1 FROM events WHERE id=json_extract(a.detail,'$.event_id')) OR EXISTS(SELECT 1 FROM ssh_lifecycle WHERE id=json_extract(a.detail,'$.event_id'))))`, activationID).Scan(&invalid); err != nil || invalid {
		return nil, ErrRegionalActivity
	}
	var raw string
	err = tx.QueryRowContext(ctx, `SELECT intent FROM regional_activity_pending WHERE id=1`).Scan(&raw)
	if pending == nil {
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, ErrRegionalActivity
		}
		return f, nil
	}
	var i RegionalActivityIntent
	if err != nil || len(raw) > 16<<10 || json.Unmarshal([]byte(raw), &i) != nil || i.regionalActivityReservation != *pending || !i.valid() {
		return nil, ErrRegionalActivity
	}
	encoded, err := json.Marshal(i)
	if err != nil || string(encoded) != raw {
		return nil, ErrRegionalActivity
	}
	f.Pending = &i
	return f, nil
}

func (s *Store) RegionalActivityFence(ctx context.Context) (*RegionalActivityFence, error) {
	var result *RegionalActivityFence
	err := s.Read(ctx, func(tx *sql.Tx) error {
		var err error
		result, err = s.regionalActivityFence(ctx, tx)
		return err
	})
	return result, err
}

func (s *Store) reserveRegionalActivity(ctx context.Context, tx *sql.Tx, f *RegionalActivityFence, operation, event string, change enterprise.ActivityChange) (*RegionalActivityIntent, error) {
	key := change.Key()
	kind, _, _ := strings.Cut(key, "/")
	digest, err := change.SHA256()
	i := RegionalActivityIntent{regionalActivityReservation: regionalActivityReservation{Key: key, Kind: kind, Operation: operation, EventID: event,
		ChangeSHA256: digest, Previous: f.Confirmed}, Change: change}
	if err != nil || f.Pending != nil || !i.valid() {
		return nil, ErrRegionalActivity
	}
	raw, err := json.Marshal(i)
	if err != nil || len(raw) > 16<<10 {
		return nil, ErrRegionalActivity
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO regional_activity_pending VALUES(1,?)`, string(raw)); err != nil {
		return nil, err
	}
	if err := s.Audit(ctx, tx, activityReserved, regionalActivityDetail(i.regionalActivityReservation)); err != nil {
		return nil, err
	}
	return &i, nil
}

func regionalActivityDetail(r regionalActivityReservation) map[string]any {
	return map[string]any{"key": r.Key, "kind": r.Kind, "event_id": r.EventID, "operation_id": r.Operation, "change_sha256": r.ChangeSHA256, "previous": r.Previous}
}

// Confirmation requires the next exact independently verified region head.
// A failed local acknowledgement leaves the original intent and ownership
// fence intact, so a later request or restart can complete the same commit.
func (s *Store) ConfirmRegionalActivity(ctx context.Context, i RegionalActivityIntent, next, latest enterprise.ActivityCheckpoint) error {
	if !i.valid() || !next.Valid() || !latest.Valid() || next.ActivityAuthorityIdentity != i.Previous.ActivityAuthorityIdentity || latest.ActivityAuthorityIdentity != next.ActivityAuthorityIdentity ||
		next.Sequence <= i.Previous.Sequence || next.Sequence-i.Previous.Sequence != 1 || latest.Sequence < next.Sequence || latest.Sequence == next.Sequence && latest.Head != next.Head {
		return ErrRegionalActivity
	}
	return s.Write(ctx, func(tx *sql.Tx) error {
		f, err := s.regionalActivityFence(ctx, tx)
		if err != nil || f == nil {
			return ErrRegionalActivity
		}
		if f.Confirmed.Sequence >= next.Sequence {
			var raw string
			var prior struct {
				regionalActivityReservation
				Checkpoint enterprise.ActivityCheckpoint `json:"checkpoint"`
			}
			if latest.Sequence == f.Confirmed.Sequence && latest != f.Confirmed || latest.Sequence > f.Confirmed.Sequence && (f.Pending == nil || latest.Sequence-f.Confirmed.Sequence != 1) {
				return ErrRegionalActivity
			}
			if err := tx.QueryRowContext(ctx, `SELECT detail FROM audit WHERE action=? AND json_extract(detail,'$.key')=?`, activityConfirmed, i.Key).Scan(&raw); err == nil &&
				json.Unmarshal([]byte(raw), &prior) == nil && prior.regionalActivityReservation == i.regionalActivityReservation && prior.Checkpoint == next {
				return nil
			}
			return ErrRegionalActivityChanged
		}
		if f.Pending == nil {
			return ErrRegionalActivityChanged
		}
		if f.Pending.regionalActivityReservation != i.regionalActivityReservation || f.Confirmed != i.Previous {
			return ErrRegionalActivityChanged
		}
		if latest != next {
			return ErrRegionalActivity
		}
		result, err := tx.ExecContext(ctx, `DELETE FROM regional_activity_pending WHERE id=1`)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return ErrRegionalActivity
		}
		detail := regionalActivityDetail(i.regionalActivityReservation)
		detail["checkpoint"] = next
		return s.Audit(ctx, tx, activityConfirmed, detail)
	})
}
