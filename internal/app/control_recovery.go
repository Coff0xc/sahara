package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"

	"github.com/Coff0xc/sahara/internal/backup"
	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/nodes"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
)

type controlRecovery struct {
	Schema               int  `json:"schema"`
	AuditEntries         int  `json:"audit_entries"`
	AuditKeyExercised    bool `json:"audit_key_exercised"`
	RetainedEvents       int  `json:"retained_events"`
	EncryptedEvidence    int  `json:"encrypted_evidence"`
	SSHLifecycleEvidence int  `json:"ssh_lifecycle_evidence"`
	AgentEvidence        int  `json:"agent_evidence"`
	VerifiedHandoffs     int  `json:"verified_handoffs"`
	MissingDestination   int  `json:"handoffs_missing_retained_destination"`
	UnredeemedHandoffs   int  `json:"unredeemed_handoffs"`
}

func runControlRecoveryVerify(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("control-recovery-verify", flag.ContinueOnError)
	flags.SetOutput(stderr)
	path := flags.String("database", "", "offline restored control database")
	if err := flags.Parse(args); err != nil {
		return err
	}
	key := os.Getenv("TRAP_AUDIT_KEY")
	if *path == "" || flags.NArg() != 0 || len(key) < 32 {
		return errors.New("control-recovery-verify requires --database and the original TRAP_AUDIT_KEY")
	}
	db, err := openVerificationDatabase(*path)
	if err != nil {
		return errors.New("restored control database could not be opened")
	}
	defer db.Close()
	result, err := verifyRestoredControl(ctx, db, key)
	if err != nil {
		return err
	}
	return json.NewEncoder(stdout).Encode(result)
}

// Use on a quiescent, isolated restore. Only aggregate coverage is returned.
func verifyRestoredControl(ctx context.Context, db *sql.DB, key string) (controlRecovery, error) {
	return verifyControlVersion(ctx, db, key, store.SchemaVersion)
}

func verifyControlVersion(ctx context.Context, db *sql.DB, key string, expected int) (controlRecovery, error) {
	result := controlRecovery{}
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&result.Schema); err != nil || result.Schema != expected {
		return result, errors.New("restored control schema does not match this binary")
	}
	if expected == store.SchemaVersion {
		if err := store.VerifyControlAuthority(ctx, db); err != nil {
			return result, err
		}
	}
	var integrity string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
		return result, errors.New("restored control database integrity failed")
	}
	foreignKeys, err := db.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return result, errors.New("restored control foreign key verification failed")
	}
	broken := foreignKeys.Next()
	if err := errors.Join(foreignKeys.Err(), foreignKeys.Close()); err != nil || broken {
		return result, errors.New("restored control foreign key verification failed")
	}
	center := &store.Store{DB: db, AuditKey: []byte(key)}
	if valid, err := center.VerifyAudit(ctx); err != nil || !valid {
		return result, errors.New("restored control audit chain did not verify")
	}
	if expected == store.SchemaVersion {
		if _, err := center.RegionalActivityFence(ctx); err != nil {
			return result, err
		}
	}
	if err := db.QueryRowContext(ctx, "SELECT (SELECT COUNT(*) FROM audit), (SELECT COUNT(*) FROM events)").
		Scan(&result.AuditEntries, &result.RetainedEvents); err != nil {
		return result, errors.New("restored control counts could not be read")
	}
	registry, err := nodes.New(center, 0)
	if err != nil {
		return result, errors.New("restored control keyring could not be opened")
	}
	keys, err := restoredEvidenceKeys(ctx, db, registry)
	if err != nil {
		return result, err
	}
	if err := verifyRestoredEvidence(ctx, db, keys, &result); err != nil {
		return result, err
	}
	result.AuditKeyExercised = result.AuditEntries > 0 || len(keys) > 0
	var inconsistent int
	err = db.QueryRowContext(ctx, `
 SELECT COUNT(*) FILTER (WHERE destination.id IS NOT NULL),
        COUNT(*) FILTER (WHERE h.redeemed_event<>'' AND destination.id IS NULL),
        COUNT(*) FILTER (WHERE h.redeemed_event=''),
        COUNT(*) FILTER (WHERE origin.target<>?1 OR COALESCE(source_evidence.node_id,'')<>h.node_id
          OR source_session.transport<>CASE h.destination WHEN 'ssh' THEN 'http' ELSE 'ssh' END
          OR (destination.id IS NOT NULL AND (
           COALESCE(destination_evidence.node_id,'')<>h.node_id OR origin.id=destination.id
           OR destination.target<>CASE h.destination WHEN 'ssh' THEN ?2 ELSE ?3 END
           OR destination_session.transport<>CASE h.destination WHEN 'ssh' THEN 'ssh' ELSE 'http' END)))
 FROM workflow_handoffs h JOIN events origin ON origin.id=h.origin_event
 JOIN sessions source_session ON source_session.id=origin.session_id
 LEFT JOIN event_evidence source_evidence ON source_evidence.event_id=origin.id
 LEFT JOIN events destination ON destination.id=h.redeemed_event
 LEFT JOIN sessions destination_session ON destination_session.id=destination.session_id
 LEFT JOIN event_evidence destination_evidence ON destination_evidence.event_id=destination.id`, job.Preview, job.Open, job.Receipt).
		Scan(&result.VerifiedHandoffs, &result.MissingDestination, &result.UnredeemedHandoffs, &inconsistent)
	if err != nil || inconsistent > 0 {
		return result, errors.New("restored task handoff bindings did not verify")
	}
	return result, nil
}

func restoredEvidenceKeys(ctx context.Context, db *sql.DB, registry *nodes.Registry) (map[string][]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT id FROM nodes WHERE evidence_key<>'' UNION SELECT node_id FROM event_evidence
 UNION SELECT node_id FROM agent_events UNION SELECT node_id FROM ssh_connections`)
	if err != nil {
		return nil, errors.New("restored node key inventory could not be read")
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, errors.New("restored node key inventory could not be read")
		}
		ids = append(ids, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, errors.New("restored node key inventory could not be read")
	}
	keys := make(map[string][]string, len(ids))
	for _, id := range ids {
		keys[id], err = registry.EvidenceKeys(ctx, id)
		if err != nil {
			return nil, errors.New("restored node keyring did not verify")
		}
	}
	return keys, nil
}

func verifyRestoredEvidence(ctx context.Context, db *sql.DB, keys map[string][]string, result *controlRecovery) error {
	failure := errors.New("restored encrypted evidence did not verify")
	rows, err := db.QueryContext(ctx, `
 SELECT kind,event_id,node_id,CASE WHEN length(CAST(sealed AS BLOB))<=14336 THEN sealed END,
        sensor_id,transport,metadata,connection,stage,observed_at FROM (
 SELECT 'event' AS kind,r.event_id,r.node_id,r.sealed,s.sensor_id,s.transport,
        '' AS metadata,'' AS connection,'' AS stage,0 AS observed_at
 FROM event_evidence r JOIN events e ON e.id=r.event_id JOIN sessions s ON s.id=e.session_id
 UNION ALL
 SELECT 'ssh',l.id,c.node_id,l.sealed,c.sensor_id,'ssh',l.metadata,c.id,l.stage,l.observed_at
 FROM ssh_lifecycle l JOIN ssh_connections c ON c.id=l.connection_id
 UNION ALL
 SELECT 'agent',a.id,a.node_id,a.evidence,a.node_id||'-agent','agent','','','',0 FROM agent_events a)`)
	if err != nil {
		return failure
	}
	defer rows.Close()
	for rows.Next() {
		var kind, eventID, nodeID, sealed, sensorID, protocol, metadata, connection, stage string
		var observedAt float64
		if err := rows.Scan(&kind, &eventID, &nodeID, &sealed, &sensorID, &protocol, &metadata, &connection, &stage, &observedAt); err != nil ||
			!(nodes.Identity{ID: nodeID}).Owns(sensorID, protocol) {
			return failure
		}
		var opened model.Evidence
		for _, key := range keys[nodeID] {
			opened, err = evidence.Open(key, sealed)
			if err == nil {
				break
			}
		}
		if opened.EventID.String() != eventID || opened.SensorID != sensorID || opened.Protocol != protocol {
			return failure
		}
		switch kind {
		case "event":
			result.EncryptedEvidence++
		case "agent":
			result.AgentEvidence++
		case "ssh":
			var lifecycle model.SSHLifecycle
			if err := json.Unmarshal([]byte(metadata), &lifecycle); err != nil {
				return failure
			}
			fingerprint, err := lifecycle.Fingerprint()
			if err != nil || lifecycle.ConnectionID != connection || string(lifecycle.Stage) != stage ||
				fingerprint != opened.InputSHA256 || opened.Terminal != nil || opened.ObservedAt != observedAt {
				return failure
			}
			result.SSHLifecycleEvidence++
		}
	}
	if err := rows.Err(); err != nil {
		return failure
	}
	return nil
}

func restoreReplica(ctx context.Context, source, dir, key string) (string, error) {
	if err := privatefile.MkdirAll(filepath.Dir(dir)); err != nil {
		return "", err
	}
	stage, err := privatefile.MkdirTemp(filepath.Dir(dir), ".replica-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	path := filepath.Join(stage, "control.db")
	if err = store.MaterializeReplica(ctx, source, path, key); err != nil {
		return "", err
	}
	db, err := openVerificationDatabase(path)
	if err != nil {
		return "", err
	}
	_, err = verifyRestoredControl(ctx, db, key)
	if err = errors.Join(err, db.Close()); err != nil {
		return "", err
	}
	return backup.Restore(ctx, path, dir, key)
}

func runRollbackExport(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("rollback-export", flag.ContinueOnError)
	flags.SetOutput(stderr)
	baseline := flags.String("baseline", "", "verified pre-upgrade schema 15 checkpoint")
	snapshot := flags.String("snapshot", "", "final quiesced current backup to retain")
	output := flags.String("output", "", "new schema 15 backup file")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected rollback-export arguments")
	}
	verify := func(ctx context.Context, db *sql.DB, key string) error {
		report, err := verifyRestoredControl(ctx, db, key)
		if err != nil {
			return err
		}
		if !report.AuditKeyExercised {
			return errors.New("no authenticated state to project")
		}
		return nil
	}
	if err := backup.ExportSchema15(ctx, *baseline, *snapshot, *output, os.Getenv("TRAP_AUDIT_KEY"), verify); err != nil {
		return err
	}
	_, err := io.WriteString(stdout, "Verified schema 15 export. Retain the complete current snapshot and keys. Keep newer collectors paused until compatibility is verified.\n")
	return err
}
