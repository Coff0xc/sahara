package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNotificationOverflowPreservesEvidenceAndDuplicateInput(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "control.db"), strings.Repeat("a", 48))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.DB.Exec(`INSERT INTO connectors VALUES('connector','Lab','','','active',1,1,1);
 INSERT INTO sessions(id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets)
 VALUES('session','synthetic','key','private','http',1,1,3,'observed',0,'unknown','[]','','','[]')`); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(3001, 0)
	for seq, id := range []string{"first", "second", "second"} {
		err := db.Write(ctx, func(tx *sql.Tx) error {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 VALUES(?,'session',?,1,'root','GET','[]','observed',0,'{}')`, id, seq+1); err != nil {
				return err
			}
			return enqueueNotificationTx(ctx, tx, id, "alert.raised", nil, now, 1)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	var evidence, notifications, jobs, omitted, backlog int
	if err := db.DB.QueryRow(`SELECT (SELECT count(*) FROM events),(SELECT count(*) FROM notification_events),
 (SELECT count(*) FROM notification_deliveries),(SELECT total FROM notification_counters WHERE name='omitted_capacity'),
 (SELECT total FROM notification_counters WHERE name='backlog')`).Scan(&evidence, &notifications, &jobs, &omitted, &backlog); err != nil ||
		evidence != 2 || notifications != 2 || jobs != 1 || omitted != 1 || backlog != 1 {
		t.Fatalf("overflow: evidence=%d notices=%d jobs=%d omissions=%d pending=%d err=%v", evidence, notifications, jobs, omitted, backlog, err)
	}
	if _, err := db.DB.Exec("UPDATE notification_deliveries SET status='delivered'"); err != nil {
		t.Fatal(err)
	}
	if err := db.DB.QueryRow("SELECT total FROM notification_counters WHERE name='backlog'").Scan(&backlog); err != nil || backlog != 0 {
		t.Fatalf("backlog did not recover: %d %v", backlog, err)
	}
}

func TestNotificationGroupUsesOptedInKindAndConnectorRevision(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "control.db"), strings.Repeat("a", 48))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.DB.Exec("INSERT INTO connectors VALUES('connector','Lab','','','active',1,1,1)"); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(3001, 0)
	detail := map[string]any{"node_id": "synthetic", "decoy_id": "fixture", "generation": 1}
	for i, id := range []string{"a", "b", "b", "c", "d", "e"} {
		err := db.Write(ctx, func(tx *sql.Tx) error {
			kind := "decoy.hit"
			switch i {
			case 3:
				if _, err := tx.Exec("UPDATE connectors SET version=2"); err != nil {
					return err
				}
			case 4:
				kind = "alert.raised"
			case 5:
				// After a claimed attempt, clock correction or approved replay
				// must never change the signed aggregate.
				if _, err := tx.Exec("UPDATE notification_groups SET closed=1 WHERE connector_version=2"); err != nil {
					return err
				}
			}
			return enqueueNotificationTx(ctx, tx, id, kind, detail, now, 10)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	var original, revised, events, groups, jobs, aggregated int
	if err := db.DB.QueryRow(`SELECT
 (SELECT event_count FROM notification_groups WHERE connector_version=1),
 (SELECT event_count FROM notification_groups WHERE connector_version=2),
 (SELECT count(*) FROM notification_events),(SELECT count(*) FROM notification_groups),
 (SELECT count(*) FROM notification_deliveries),(SELECT total FROM notification_counters WHERE name='aggregated')`).
		Scan(&original, &revised, &events, &groups, &jobs, &aggregated); err != nil ||
		original != 2 || revised != 1 || events != 5 || groups != 2 || jobs != 4 || aggregated != 1 {
		t.Fatalf("grouping original=%d revised=%d immutable=%d groups=%d jobs=%d grouped=%d err=%v",
			original, revised, events, groups, jobs, aggregated, err)
	}
}
