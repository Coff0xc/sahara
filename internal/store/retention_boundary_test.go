package store

import (
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func boundaryFixtureRows(t *testing.T, s *Store) boundaryRows {
	t.Helper()
	var all boundaryRows
	err := s.Read(t.Context(), func(tx *sql.Tx) error {
		all = boundaryRows{}
		for table := range retentionBoundaryKeys {
			var exists bool
			if err := tx.QueryRowContext(t.Context(), "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name=?)", table).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				continue
			}
			keys, err := queryBoundaryKeys(t.Context(), tx, "SELECT "+boundaryKey(table, "")+" FROM "+ident(table))
			if err != nil {
				return err
			}
			if err := all.add(table, keys); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return all
}

func boundaryDifference(t *testing.T, before, after boundaryRows) boundaryRows {
	t.Helper()
	actual := boundaryRows{}
	for table, keys := range before {
		gone := map[string]bool{}
		for key := range keys {
			if !after[table][key] {
				gone[key] = true
			}
		}
		if err := actual.add(table, gone); err != nil {
			t.Fatal(err)
		}
	}
	return actual
}

func TestRetentionBoundaryPreviewSynthetic(t *testing.T) {
	t.Run("complete original scope", func(t *testing.T) {
		// readRetentionFixture creates a new private temporary store. Only
		// this synthetic fixture is subsequently used with deleteExpired.
		s, _, b := readRetentionFixture(t)
		ctx, at := t.Context(), time.Now().UTC()
		id := b.Outcomes[0].EventID
		searchExec(t, s, enterpriseHoldSchema)
		searchExec(t, s, `INSERT INTO sessions(id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets)
 VALUES ('held-session','node-01-http','held','fixture','http',1,1,1,'observed',0,'unknown','[]','','','[]');
 INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
 VALUES ('held-event','held-session',1,1,'test','GET','[]','observed',0,'{}');
 INSERT INTO enterprise_holds VALUES ('session','held-session',?1),('agent','expired-hold',1);
 INSERT INTO evidence_access_requests(id,requester,session_ref,resource,object_id,reason,state,requested,expires,version)
 VALUES ('expired','fixture','fixture','session','held-session','fixture','approved',1,1,1);
 INSERT INTO agent_events VALUES ('old-agent','node-01','a','p','e','action','r','s',0,0,'','[]','sealed',1);
 INSERT INTO ssh_connections VALUES ('old-connection','node-01','s','k','peer','source',1);
 INSERT INTO ssh_lifecycle VALUES ('old-close','old-connection','closed',1,1,'{}','sealed','fingerprint');
 INSERT INTO budget VALUES ('2000-01-01','fixture',1);
 INSERT INTO connectors(id,label,url,secret,status,version,created,updated) VALUES ('fixture','fixture','https://example.test','fixture','active',1,1,1);
 INSERT INTO notification_events VALUES ('finished','fixture','{}',1),('pending','fixture','{}',1);
 INSERT INTO notification_deliveries(id,connector_id,event_id,status,next_attempt,created,updated)
 VALUES ('finished-delivery','fixture','finished','delivered',1,1,1),('pending-delivery','fixture','pending','pending',1,1,1)`, at.Add(time.Hour).Unix())
		searchExec(t, s, "INSERT INTO event_risk VALUES (?,'{}')", id)
		searchExec(t, s, "INSERT INTO event_commands VALUES (?,'fixture')", id)
		searchExec(t, s, "INSERT INTO credential_links VALUES (?,'credential','placement','key','derived_v1','generated')", id)
		searchExec(t, s, "INSERT INTO credential_gaps VALUES ('credential')")
		if err := s.Write(ctx, func(tx *sql.Tx) error {
			if err := s.ensureInvestigations(ctx, tx); err != nil {
				return err
			}
			for i, status := range []string{"missing", "review"} {
				if err := s.Audit(ctx, tx, "workflow_investigation_recorded", map[string]any{"fixture": i}); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO workflow_investigation_revisions
 VALUES ((SELECT max(id) FROM audit),'gone',1,?,'also-gone','node-01',?,'fixture',1)`, i+1, status); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		before := boundaryFixtureRows(t, s)
		if p, err := s.PreviewRetentionBoundary(ctx, at, 7, 1, false); !errors.Is(err, ErrRetentionBoundary) || p.ScopeVerified {
			t.Fatal("split an investigation history", p, err)
		}
		if p, err := s.PreviewRetentionBoundary(ctx, at, 7, 32, true); !errors.Is(err, ErrRetentionBoundary) || !p.ArchiveRequired || p.ScopeVerified {
			t.Fatal("archive-required site preview allowed", p, err)
		}
		p, err := s.PreviewRetentionBoundary(ctx, at, 7, 32, false)
		if err != nil || !p.ScopeVerified || p.Next == nil || p.Next.Rule != "workflow_investigation_revisions" || p.Next.Rows != 2 || !p.InvestigationPresent {
			t.Fatal(p, err)
		}
		if again, err := s.PreviewRetentionBoundary(ctx, at, 7, 32, false); err != nil || !reflect.DeepEqual(again, p) {
			t.Fatal("preview was not deterministic", again, err)
		}
		if after := boundaryFixtureRows(t, s); !reflect.DeepEqual(after, before) {
			t.Fatal("preview altered fixture")
		}
		var counts map[string]int64
		if err := s.Write(ctx, func(tx *sql.Tx) error {
			var err error
			counts, err = s.deleteExpired(ctx, tx, at, 7)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		for _, rule := range p.Rules {
			if rule.Table != "event_evidence" && counts[rule.Table] != int64(rule.Rows) {
				t.Fatalf("rule count mismatch: %s", rule.Table)
			}
		}
		after := boundaryFixtureRows(t, s)
		got := boundaryBatch("all", p.Full.DirectRows, boundaryDifference(t, before, after))
		if !reflect.DeepEqual(got, p.Full) {
			t.Fatalf("logical deletion scope differs: got %+v; want %+v", got, p.Full)
		}
		if !after["events"][`["held-event"]`] || !after["notification_events"][`["pending"]`] {
			t.Fatal("protected records missing")
		}
		if valid, err := s.VerifyAudit(ctx); err != nil || !valid {
			t.Fatal("invalid audit after original synthetic prune", err)
		}
		t.Logf("full difference: %d pre-existing rows across %d tables; first whole history: %d rows; retained hold and pending delivery preserved; split group and archive requirement rejected", got.Rows, len(got.Tables), p.Next.Rows)
		// A nullable key on a retained (not selected) legacy TEXT PK also
		// invalidates the key-identity proof for the entire snapshot.
		searchExec(t, s, `INSERT INTO evidence_access_requests(id,requester,session_ref,resource,object_id,reason,state,requested,expires,version)
 VALUES (NULL,'fixture','fixture','session','held-session','fixture','approved',1,?,1)`, at.Add(time.Hour).Unix())
		if p, err := s.PreviewRetentionBoundary(ctx, at, 7, 32, false); !errors.Is(err, ErrRetentionBoundary) || p.ScopeVerified || !strings.Contains(err.Error(), "nullable identity in evidence_access_requests") {
			t.Fatal("nullable retained row identity accepted", p, err)
		}
		searchExec(t, s, "UPDATE evidence_access_requests SET id='fixture-repaired' WHERE id IS NULL")
		searchExec(t, s, "CREATE TABLE unfamiliar(id TEXT PRIMARY KEY,event TEXT REFERENCES events(id) ON DELETE CASCADE)")
		if p, err := s.PreviewRetentionBoundary(ctx, at, 7, 32, false); !errors.Is(err, ErrRetentionBoundary) || p.ScopeVerified {
			t.Fatal("unrecognized event cascade accepted", p, err)
		}
	})
	t.Run("normal event batch", func(t *testing.T) {
		s, _, b := readRetentionFixture(t)
		ctx, at := t.Context(), time.Now().UTC()
		before := boundaryFixtureRows(t, s)
		if p, err := s.PreviewRetentionBoundary(ctx, at, 7, 1, false); !errors.Is(err, ErrRetentionBoundary) || p.ScopeVerified {
			t.Fatal("one row limit ignored FK children", p, err)
		}
		p, err := s.PreviewRetentionBoundary(ctx, at, 7, 16, false)
		if err != nil || !p.ScopeVerified || p.Next == nil || p.Next.Rule != "events" || p.Next.DirectRows != 1 || p.Next.Rows > 16 {
			t.Fatal(p, err)
		}
		got := map[string]int{}
		for _, scope := range p.Next.Tables {
			got[scope.Table] = scope.Rows
		}
		for _, table := range []string{"events", "requests", "event_evidence", "swarm_read_results", "siem_offsets", "center_event_hours"} {
			if got[table] != 1 {
				t.Fatalf("candidate missing %s: %+v", table, got)
			}
		}
		if got["sessions"] != 0 || !reflect.DeepEqual(boundaryFixtureRows(t, s), before) {
			t.Fatal("candidate cascaded into parent session or changed fixture")
		}
		// Independently verify the selected event's entire closure on the
		// private synthetic fixture, with the read result removed first as in
		// the original maintenance rule. This is not a product execution path.
		id := b.Outcomes[0].EventID
		if err := s.Write(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, "DELETE FROM swarm_read_results WHERE event_id=?", id); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, "DELETE FROM events WHERE id=?", id)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		actual := boundaryBatch("events", 1, boundaryDifference(t, before, boundaryFixtureRows(t, s)))
		if !reflect.DeepEqual(actual, *p.Next) {
			t.Fatalf("candidate differs from actual synthetic closure: %+v != %+v", actual, *p.Next)
		}
		t.Logf("next difference: %d pre-existing rows across %d tables; %d selected event; parent session retained; one-row ceiling rejected", actual.Rows, len(actual.Tables), actual.DirectRows)
	})
}
