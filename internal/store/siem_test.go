package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestSIEMCursorBackfillsAndNeverReusesPrunedSequence(t *testing.T) {
	ctx := context.Background()
	path, key := filepath.Join(t.TempDir(), "control.db"), strings.Repeat("a", 48)
	db, err := Open(ctx, path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.DB.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("DROP TRIGGER siem_add_event; DROP TRIGGER siem_delete_event; DROP TRIGGER siem_add_close; DROP TRIGGER siem_delete_close; DROP TABLE siem_offsets; DROP TABLE siem_stream; PRAGMA user_version=16")
	exec(`INSERT INTO sessions(id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets)
 VALUES('legacy-session','node-http','fixture','private-peer','http',1,5,3,'observed',0,'unknown','[]','','','[]')`)
	const insert = `INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 VALUES(?,'legacy-session',?,?,'root','GET','[]','observed',0,'{}')`
	exec(insert, "first", 1, 100)
	exec(insert, "second", 2, 101)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(ctx, path, key)
	if err != nil {
		t.Fatal(err)
	}
	first, err := db.SIEMPage(ctx, "", 0, 1)
	if err != nil || first.NextCursor != 1 || !first.HasMore || len(first.Events) != 1 ||
		first.Events[0].Event.Action != "root" || first.Events[0].Sahara.Risk != nil {
		t.Fatalf("backfill: %+v %v", first, err)
	}
	exec("DELETE FROM events WHERE id='second'")
	exec(insert, "third", 3, 99)
	second, err := db.SIEMPage(ctx, first.StreamID, first.NextCursor, 1)
	if err != nil || second.NextCursor != 3 || second.Missing != 1 || second.HasMore || len(second.Events) != 1 ||
		!second.Events[0].Timestamp.Before(first.Events[0].Timestamp) {
		t.Fatalf("after retention and out-of-order timestamps: %+v %v", second, err)
	}
	exec("DELETE FROM events")
	empty, err := db.SIEMPage(ctx, first.StreamID, 0, 1)
	if err != nil || empty.NextCursor != 3 || empty.Missing != 3 || len(empty.Events) != 0 {
		t.Fatalf("empty retained suffix: %+v %v", empty, err)
	}
}
