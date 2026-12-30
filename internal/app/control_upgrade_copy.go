package app

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

type upgradeControlState struct {
	coverage           controlRecovery
	rows               retainedControl
	nodes              int
	offsets, highWater int64
}

func inspectUpgradeControl(ctx context.Context, path, key string, version int) (upgradeControlState, error) {
	return inspectStandaloneControl(ctx, path, key, version, true)
}

// Only a newly upgraded database must have empty schema 23 additions.
// A normal backup of an established schema 23 center preserves those rows.
func inspectStandaloneControl(ctx context.Context, path, key string, version int, upgrading bool) (upgradeControlState, error) {
	var v upgradeControlState
	if !standaloneQuiet(path) {
		return v, errControlUpgradeBusy
	}
	db, err := snapshotDatabase(path)
	if err != nil {
		return v, errControlUpgradeLayout
	}
	defer db.Close()
	if store.CheckControlUpgradeLayout(ctx, db, version) != nil {
		return v, errControlUpgradeLayout
	}
	var paired int
	if db.QueryRowContext(ctx, "SELECT count(*) FROM recovery_pair").Scan(&paired) != nil || paired != 0 {
		return v, errControlUpgradeScope
	}
	if upgrading && version == store.SchemaVersion {
		var nonempty bool
		if db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM investigation_case_assignments)
 OR EXISTS(SELECT 1 FROM investigation_case_assignment_history)
 OR EXISTS(SELECT 1 FROM evidence_access_requests)`).Scan(&nonempty) != nil || nonempty {
			return v, errControlUpgradeReconcile
		}
	}
	v.coverage, err = verifyControlVersion(ctx, db, key, version)
	if errors.Is(err, store.ErrControlStreamAuthority) {
		return v, errControlUpgradeReconcile
	}
	if err != nil || !v.coverage.AuditKeyExercised {
		return v, errRetentionEvidence
	}
	// Ensure every retained event and closed SSH session has exactly one
	// offset of the right kind. Preserve holes left by historical retention.
	var first, last, expected int64
	var missing bool
	err = db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM nodes),
 (SELECT count(*) FROM events)+(SELECT count(*) FROM ssh_lifecycle WHERE stage='closed'),
 (SELECT count(*) FROM siem_offsets),
 coalesce((SELECT min(sequence) FROM siem_offsets),1),
 coalesce((SELECT max(sequence) FROM siem_offsets),0),
 coalesce((SELECT seq FROM sqlite_sequence WHERE name='siem_offsets'),0),
 EXISTS(SELECT 1 FROM events e WHERE NOT EXISTS
   (SELECT 1 FROM siem_offsets o WHERE o.kind='interaction' AND o.source_id=e.id))
 OR EXISTS(SELECT 1 FROM ssh_lifecycle s WHERE s.stage='closed' AND NOT EXISTS
   (SELECT 1 FROM siem_offsets o WHERE o.kind='ssh_closed' AND o.source_id=s.id))`).
		Scan(&v.nodes, &expected, &v.offsets, &first, &last, &v.highWater, &missing)
	if err != nil || missing || expected != v.offsets || first < 1 || last > v.highWater {
		return v, errControlUpgradeReconcile
	}
	v.rows, err = measureControl(ctx, path)
	stream, streamErr := uuid.Parse(v.rows.Stream)
	if err != nil || streamErr != nil || stream == uuid.Nil || stream.String() != v.rows.Stream || !standaloneQuiet(path) {
		return v, errControlUpgradeReconcile
	}
	return v, nil
}

func (v upgradeControlState) matches(other upgradeControlState, renewed bool) bool {
	// The pre-upgrade and rollback schemas are both 22. For the upgrade,
	// inspectUpgradeControl has checked the exact DDL and empty new tables.
	coverage := v.coverage
	extra := 0
	if renewed && other.coverage.Schema == store.SchemaVersion {
		coverage.Schema = store.SchemaVersion
		extra = 3
	}
	if coverage != other.coverage || v.nodes != other.nodes || v.offsets != other.offsets || v.highWater != other.highWater ||
		(v.rows.Stream != other.rows.Stream) != renewed || len(other.rows.Tables) != len(v.rows.Tables)+extra {
		return false
	}
	if extra == 0 {
		return maps.Equal(v.rows.Tables, other.rows.Tables)
	}
	for name, sum := range v.rows.Tables {
		if found, ok := other.rows.Tables[name]; !ok || found != sum {
			return false
		}
	}
	return true
}

// The only writable database is the just-decrypted, authenticated copy.
// Never route a schema 22 rollback through Open, which runs current DDL.
func (o *controlUpgrade) recoverCopy(ctx context.Context, source *upgradeControlState) (err error) {
	archive, err := readRetentionInput(ctx, o.archive, maxRetentionDatabase+(64<<20))
	if err != nil || archive.hash != o.pin {
		return errSnapshotVerify
	}
	parent := os.TempDir()
	if o.export != "" {
		parent = filepath.Dir(o.export)
	}
	if !retentionSpace(parent, archive.info.Size()*2, o.reserve()) {
		return errControlUpgradeSpace
	}
	stage, err := privatefile.MkdirTemp(parent, ".sahara-control-upgrade-")
	if err != nil {
		return errSnapshotIO
	}
	defer func() {
		if os.RemoveAll(stage) != nil {
			err = errSnapshotIO
		}
	}()
	m, err := decodeSiteArchive(ctx, o.archive, stage, o.pass)
	if err != nil || m.Schema != previousSiteSchema || len(m.Files) != 2 || m.Files[0].Name != "checkpoint.name" ||
		m.Files[0].Size > 256 || m.Files[1].Name != "control.db" || m.Files[1].Size < 1 || m.Files[1].Size > maxRetentionDatabase {
		return errSnapshotVerify
	}
	if source != nil && (!m.Created.Equal(*o.report.BackupAt) || m.Files[1].Hash != o.source.hash) {
		return errSnapshotChanged
	}
	path := filepath.Join(stage, "control.db")
	marker, err := readUpdateFile(filepath.Join(stage, "checkpoint.name"), 256)
	if err != nil {
		return errSnapshotVerify
	}
	name, err := checkpointName(ctx, path, m.Created.UTC().Format(checkpointLayout), o.cfg.AuditKey)
	if err != nil || name != string(marker) {
		return errSnapshotVerify
	}
	before, err := inspectUpgradeControl(ctx, path, o.cfg.AuditKey, previousSiteSchema)
	if err != nil {
		return err
	}
	if source != nil && !source.matches(before, false) {
		return errControlUpgradeReconcile
	}
	if !archive.unchanged(ctx) || !o.unchanged(ctx) {
		return errSnapshotChanged
	}
	o.describe(before)
	o.report.Verified, o.report.BackupAt, o.report.BackupSHA256 = true, &m.Created, archive.hash
	if o.export == "" {
		o.report.Action = "verified"
		return nil
	}
	if !retentionSpace(parent, archive.info.Size(), o.reserve()) {
		return errControlUpgradeSpace
	}
	if o.verify {
		err = renewSnapshotControl(ctx, "", path, false)
		o.report.Action = "restored"
	} else {
		db, openErr := store.OpenStagedBackup(ctx, path, o.cfg.AuditKey)
		if openErr != nil {
			return errControlUpgradeReconcile
		}
		err = errors.Join(db.ResetRestoredIdentity(ctx), db.Close())
		o.report.Action, o.report.NewEmptyTables = "upgraded", 3
	}
	if err != nil || !standaloneQuiet(path) {
		return errControlUpgradeReconcile
	}
	after, err := inspectUpgradeControl(ctx, path, o.cfg.AuditKey, o.report.TargetSchema)
	if err != nil || !before.matches(after, true) {
		return errControlUpgradeReconcile
	}
	if !archive.unchanged(ctx) || !o.unchanged(ctx) {
		return errSnapshotChanged
	}
	if privatefile.Mkdir(o.export) != nil || privatefile.Publish(path, filepath.Join(o.export, "control.db")) != nil {
		return errSnapshotIO
	}
	o.report.StreamRenewed = true
	o.report.MatchedTables = len(before.rows.Tables)
	return nil
}
