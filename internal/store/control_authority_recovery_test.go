package store

import (
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
)

func authorityRecoveryDB(t *testing.T, path, mode string) *sql.DB {
	t.Helper()
	dsn, err := sqliteutil.DSN(path, url.Values{"mode": {mode}})
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestControlAuthorityRejectsLostPairManifest(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "control.db")
	secondary := filepath.Join(t.TempDir(), "replica.db")
	key := strings.Repeat("g", 48)
	writer, err := OpenWriter(ctx, path, key, secondary)
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.Heartbeat(ctx, "fixture", 1); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	// Only the new private synthetic primary is changed. A partial restore
	// may retain all persistent writer guards but lose its pairing row.
	primaryDB := authorityRecoveryDB(t, path, "rw")
	var guards int
	if err := primaryDB.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE type='trigger' AND name GLOB 'protect_*'").Scan(&guards); err != nil || guards == 0 {
		t.Fatal("fixture has no durable paired writer guards", err)
	}
	if _, err := primaryDB.ExecContext(ctx, "DELETE FROM recovery_pair"); err != nil {
		t.Fatal(err)
	}
	if err := primaryDB.Close(); err != nil {
		t.Fatal(err)
	}
	writer, err = OpenWriter(ctx, path, key, "")
	if err == nil {
		mutation := writer.Heartbeat(ctx, "fixture", 2)
		_ = writer.Close()
		primaryDB = authorityRecoveryDB(t, path, "ro")
		replicaDB := authorityRecoveryDB(t, secondary, "ro")
		var primary, mirrored int
		if primaryDB.QueryRowContext(ctx, "SELECT pending FROM sensors WHERE id='fixture'").Scan(&primary) != nil || replicaDB.QueryRowContext(ctx, "SELECT pending FROM copy_sensors WHERE id='fixture'").Scan(&mirrored) != nil {
			t.Fatal("could not independently compare the paired database fixture")
		}
		t.Fatalf("missing pair row admitted a standalone writer: mutation=%v primary=%d replica=%d", mutation, primary, mirrored)
	}
	if !errors.Is(err, ErrControlAuthority) {
		t.Fatalf("missing pair row did not return an authority refusal: %v", err)
	}
	primaryDB = authorityRecoveryDB(t, path, "ro")
	replicaDB := authorityRecoveryDB(t, secondary, "ro")
	var primary, mirrored, rows, currentGuards int
	if err := primaryDB.QueryRowContext(ctx, "SELECT (SELECT pending FROM sensors WHERE id='fixture'),(SELECT count(*) FROM recovery_pair),(SELECT count(*) FROM sqlite_schema WHERE type='trigger' AND name GLOB 'protect_*')").Scan(&primary, &rows, &currentGuards); err != nil || primary != 1 || rows != 0 || currentGuards != guards {
		t.Fatal("refused startup altered the damaged primary", primary, rows, currentGuards, err)
	}
	if err := replicaDB.QueryRowContext(ctx, "SELECT pending FROM copy_sensors WHERE id='fixture'").Scan(&mirrored); err != nil || mirrored != 1 {
		t.Fatal("refused startup altered the independent replica", mirrored, err)
	}
}

func TestControlAuthorityRejectsLostSIEMIdentity(t *testing.T) {
	for _, fixture := range []struct{ name, change, check string }{
		{"missing identity", "DELETE FROM siem_stream; DROP TRIGGER siem_add_event; DROP TRIGGER siem_delete_event; DROP TRIGGER siem_add_close; DROP TRIGGER siem_delete_close", "SELECT count(*) FROM siem_stream WHERE id=1"},
		{"invalid identity", "UPDATE siem_stream SET uuid='invalid'", "SELECT count(*) FROM siem_stream WHERE uuid<>'invalid'"},
		{"missing cursor trigger", "DROP TRIGGER siem_add_event", "SELECT count(*) FROM sqlite_schema WHERE type='trigger' AND name='siem_add_event'"},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			ctx := t.Context()
			path, key := filepath.Join(t.TempDir(), "control.db"), strings.Repeat("h", 48)
			s, err := Open(ctx, path, key)
			if err != nil {
				t.Fatal(err)
			}
			var original string
			if err := s.DB.QueryRowContext(ctx, "SELECT uuid FROM siem_stream WHERE id=1").Scan(&original); err != nil {
				t.Fatal(err)
			}
			if _, err := s.DB.ExecContext(ctx, fixture.change); err != nil {
				t.Fatal(err)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			s, err = Open(ctx, path, key)
			if err == nil {
				var current string
				_ = s.DB.QueryRowContext(ctx, "SELECT uuid FROM siem_stream WHERE id=1").Scan(&current)
				_ = s.Close()
				t.Fatalf("damaged SIEM authority was accepted: original=%q current=%q", original, current)
			}
			if !errors.Is(err, ErrControlAuthority) {
				t.Fatal("SIEM refusal did not identify the lost authority", err)
			}
			db := authorityRecoveryDB(t, path, "ro")
			var rows int
			if err := db.QueryRowContext(ctx, fixture.check).Scan(&rows); err != nil || rows != 0 {
				t.Fatal("refused startup rebuilt the missing authority", rows, err)
			}
		})
	}
}

func TestControlAuthorityRejectsLostSIEMWatermark(t *testing.T) {
	ctx := t.Context()
	path, key := filepath.Join(t.TempDir(), "control.db"), strings.Repeat("q", 48)
	s, err := Open(ctx, path, key)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO sessions(id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets)
 VALUES('synthetic-session','fixture-http','fixture','private-peer','http',1,2,1,'observed',0,'unknown','[]','','','[]')`); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 VALUES('synthetic-event','synthetic-session',1,2,'status','GET','[]','observed',0,'{}')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	page, err := s.SIEMPage(ctx, "", 0, 1)
	if err != nil || page.HighWatermark != 1 || len(page.Events) != 1 {
		t.Fatalf("fixture did not have a committed cursor: %+v %v", page, err)
	}
	if _, err := s.DB.ExecContext(ctx, "DELETE FROM sqlite_sequence WHERE name='siem_offsets'"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(ctx, path, key)
	if err == nil {
		_ = s.Close()
		t.Fatal("missing high-water record admitted a stream with a retained cursor")
	}
	if !errors.Is(err, ErrControlAuthority) {
		t.Fatal(err)
	}
	db := authorityRecoveryDB(t, path, "ro")
	var waterRows, retained int
	if err := db.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM sqlite_sequence WHERE name='siem_offsets'),(SELECT count(*) FROM siem_offsets)").Scan(&waterRows, &retained); err != nil || waterRows != 0 || retained != 1 {
		t.Fatal("refusal changed committed cursor or lost high-water record", waterRows, retained, err)
	}
}

func TestControlAuthorityRejectsDamagedPairGuards(t *testing.T) {
	for _, fixture := range []struct{ name, change string }{
		{"nonquiescent pair row", "UPDATE recovery_pair SET writing=1"},
		{"invalid pair commit", "UPDATE recovery_pair SET commit_id='invalid'"},
		{"lost guard", `DROP TRIGGER "protect_UPDATE_sensors"`},
		{"changed guard", `DROP TRIGGER "protect_UPDATE_sensors"; CREATE TRIGGER "protect_UPDATE_sensors" BEFORE UPDATE ON sensors BEGIN SELECT 1; END`},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			ctx := t.Context()
			path, replica := filepath.Join(t.TempDir(), "control.db"), filepath.Join(t.TempDir(), "replica.db")
			key := strings.Repeat("j", 48)
			s, err := OpenWriter(ctx, path, key, replica)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			db := authorityRecoveryDB(t, path, "rw")
			if _, err := db.ExecContext(ctx, fixture.change); err != nil {
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			s, err = OpenWriter(ctx, path, key, replica)
			if err == nil {
				_ = s.Close()
				t.Fatal("damaged paired authority entered the normal writer path")
			}
			if !errors.Is(err, ErrControlAuthority) {
				t.Fatal("damaged pair refused for an unrelated reason", err)
			}
		})
	}
}

func TestControlAuthorityAllowsVerifiedStagedPairDetach(t *testing.T) {
	ctx := t.Context()
	path, replica := filepath.Join(t.TempDir(), "control.db"), filepath.Join(t.TempDir(), "replica.db")
	key := strings.Repeat("l", 48)
	writer, err := OpenWriter(ctx, path, key, replica)
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.Heartbeat(ctx, "fixture", 1); err != nil {
		t.Fatal(err)
	}
	var stream string
	if err := writer.DB.QueryRowContext(ctx, "SELECT uuid FROM siem_stream WHERE id=1").Scan(&stream); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	stage, err := privatefile.MkdirTemp(t.TempDir(), "restore-")
	if err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(stage, "control.db")
	if err := privatefile.WriteExclusive(destination, data); err != nil {
		t.Fatal(err)
	}
	copy, err := OpenStagedBackup(ctx, destination, key)
	if err != nil {
		t.Fatal(err)
	}
	if err := copy.ResetRestoredIdentity(ctx); err != nil {
		t.Fatal(err)
	}
	if err := VerifyControlAuthority(ctx, copy.DB); err != nil {
		t.Fatal("legitimate offline detach failed authority verification", err)
	}
	var renewed string
	if err := copy.DB.QueryRowContext(ctx, "SELECT uuid FROM siem_stream WHERE id=1").Scan(&renewed); err != nil || stream == renewed {
		t.Fatal("restored cursor authority did not get a new identity", err)
	}
	if err := copy.Close(); err != nil {
		t.Fatal(err)
	}
	copy, err = OpenWriter(ctx, destination, key, "")
	if err != nil {
		t.Fatal("detached private copy could not open as standalone", err)
	}
	if err := copy.Heartbeat(ctx, "fixture", 2); err != nil {
		t.Fatal(err)
	}
	if err := copy.Close(); err != nil {
		t.Fatal(err)
	}
	primaryDB := authorityRecoveryDB(t, path, "ro")
	replicaDB := authorityRecoveryDB(t, replica, "ro")
	var primary, mirrored int
	if primaryDB.QueryRowContext(ctx, "SELECT pending FROM sensors WHERE id='fixture'").Scan(&primary) != nil || replicaDB.QueryRowContext(ctx, "SELECT pending FROM copy_sensors WHERE id='fixture'").Scan(&mirrored) != nil || primary != 1 || mirrored != 1 {
		t.Fatal("restored private copy changed the original pair", primary, mirrored)
	}
}
