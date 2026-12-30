package regional

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/google/uuid"
)

func activityTestConfig(t *testing.T, identity ActivityIdentity) ActivityConfig {
	t.Helper()
	c := ActivityConfig{ActivityIdentity: identity}
	if Backend(identity.Backend) == SQLite {
		root, err := privatefile.MkdirTemp(t.TempDir(), "activity-")
		if err != nil {
			t.Fatal(err)
		}
		c.SQLitePath = filepath.Join(root, "activity.db")
		return c
	}
	// The existing launcher owns a dedicated ephemeral loopback cluster.
	// Use a separate schema for each authority (including recovery candidates).
	admin := postgresDB(t)
	schema := "sahara_activity_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.ExecContext(t.Context(), "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	port, err := strconv.ParseUint(os.Getenv("SAHARA_TEST_PG_PORT"), 10, 16)
	if err != nil {
		t.Fatal(err)
	}
	c.Postgres = &ReviewPostgres{Port: uint16(port), User: "sahara_lab", Database: "postgres", Password: os.Getenv("SAHARA_TEST_PG_PASSWORD"), Schema: schema}
	return c
}

func testActivityGrant(t *testing.T, scope enterprise.EventScope, now time.Time) enterprise.ActivityAuthorization {
	t.Helper()
	id, err := uuid.NewV7()
	if err != nil {
		t.Fatal(err)
	}
	return enterprise.ActivityAuthorization{ActivityAuthorizationInput: enterprise.ActivityAuthorizationInput{
		Operation: uuid.NewString(), Node: "node-01", Generation: 2, Origin: "inspection", Expires: now.Add(time.Minute).Unix()},
		Scope: scope, EventID: id.String(), Issued: now.Unix(), Issuer: enterprise.ActivityIssuer{
			Account: operator.Account{ID: "admin-a", Role: operator.Administrator, Login: operator.OIDC, Revision: 1,
				Issued: now.Add(-time.Hour).Unix(), Expires: now.Add(time.Hour).Unix(), Status: "active"},
			Session: "synthetic-reference", Policy: strings.Repeat("a", 64), Expires: now.Add(10 * time.Minute).Unix()}}
}

func testActivityRecord(t *testing.T, grant enterprise.ActivityAuthorization, now time.Time, result string, emptySignals bool) enterprise.ActivityRecord {
	t.Helper()
	e := enterprise.EventInput{Version: 2, Origin: grant.Origin, Observed: now, Received: now.Add(time.Second), Clock: "unknown", Result: result,
		Observation: model.Observation{EventID: uuid.MustParse(grant.EventID), SensorID: grant.Node + "-http", Transport: "http", Method: "GET", Target: "status",
			SessionKey: strings.Repeat("0", 64), PeerRef: strings.Repeat("0", 24)}}
	if emptySignals {
		e.Observation.Signals = []model.Signal{}
	}
	d := enterprise.Directory{Binding: grant.Scope.Binding, Revision: 1, Nodes: []enterprise.DirectoryNode{{
		Assignment: enterprise.Assignment{Node: grant.Node, Generation: grant.Generation, Zone: "dmz"}}}}
	r, err := enterprise.NewEventLedger(1).RecordVerified(grant.Scope, e, enterprise.EventAuthority{Directory: d, Node: grant.Node, Generation: grant.Generation, Origin: grant.Origin})
	if err != nil {
		t.Fatal(err)
	}
	digest, err := enterprise.ActivityInputDigest(e)
	if err != nil {
		t.Fatal(err)
	}
	return enterprise.ActivityRecord{Operation: grant.Operation, Binding: grant.Scope.Binding.Key(), EventID: grant.EventID, InputDigest: digest, Receipt: r}
}

func testActivityConflict(grant enterprise.ActivityAuthorization, record enterprise.ActivityRecord, reason string) enterprise.ActivityConflict {
	return enterprise.ActivityConflict{Binding: grant.Scope.Binding.Key(), Lineage: grant.Scope.Lineage, EventID: grant.EventID,
		InputDigest: record.InputDigest, RejectedDigest: record.Receipt.ContentDigest, Reason: reason}
}

func TestRegionalActivityAuthority(t *testing.T) {
	for _, tc := range []struct {
		name    string
		backend Backend
	}{{"SQLite", SQLite}, {"PostgreSQL", Postgres}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			scope, _ := syntheticCommit()
			identity := ActivityIdentity{Format: ActivityAuthorityFormat, ID: uuid.NewString(), Backend: string(tc.backend), Scope: scope}
			config := activityTestConfig(t, identity)
			key := []byte(strings.Repeat("k", 48))
			if _, err := OpenConfiguredActivityAuthority(ctx, config, key, false); !errors.Is(err, ErrActivityAuthority) {
				t.Fatal("normal start initialized an empty namespace", err)
			}
			a, err := OpenConfiguredActivityAuthority(ctx, config, key, true)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { a.Close() })
			genesis, err := a.Checkpoint(ctx)
			if err != nil || genesis.Sequence != 0 {
				t.Fatal(genesis, err)
			}
			now := time.Now().UTC().Truncate(time.Second)
			g1, g2 := testActivityGrant(t, scope, now), testActivityGrant(t, scope, now)
			r1 := testActivityRecord(t, g1, now, "success", true)
			q1 := testActivityConflict(g1, testActivityRecord(t, g1, now, "failure", false), enterprise.ActivityDifferentContent)
			r2 := testActivityRecord(t, g2, now, "success", false)
			q2 := testActivityConflict(g2, r2, enterprise.ActivityLegacyIdentity)
			changes := []ActivityChange{{Grant: &g1}, {Accepted: &r1}, {Conflict: &q1}, {Grant: &g2}, {Conflict: &q2}}
			if !g1.Valid() || !r1.Valid(g1) || !r2.Valid(g2) {
				t.Fatal("valid old contract does not validate")
			}
			if _, err := a.Commit(ctx, changes[0], genesis); !errors.Is(err, ErrActivityAuthority) {
				t.Fatal("write before source import accepted", err)
			}
			source := ActivityMigration{SourceSequence: 99, SourceHead: strings.Repeat("7", 64)}
			bad := r1
			bad.Receipt.ContentDigest = strings.Repeat("9", 64)
			invalid := []ActivityChange{{Grant: &g1}, {Accepted: &bad}}
			source.ChangesSHA256, err = enterprise.ActivityChangesSHA256(invalid)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := a.Import(ctx, source, invalid); !errors.Is(err, enterprise.ErrActivityAuthorization) {
				t.Fatal("invalid accepted history imported", err)
			}
			status, err := a.Status(ctx, genesis)
			if err != nil || status.Checkpoint != genesis || status.Grants != 0 || status.Migration != nil {
				t.Fatal("failed import changed authority", status, err)
			}
			source.ChangesSHA256, err = enterprise.ActivityChangesSHA256(changes)
			if err != nil {
				t.Fatal(err)
			}
			status, err = a.Import(ctx, source, changes)
			if err != nil || status.Checkpoint.Sequence != 6 || status.Grants != 2 || status.Accepted != 1 || status.Conflicts != 2 || status.Migration == nil || *status.Migration != source {
				t.Fatal(status, err)
			}
			imported := status.Checkpoint
			repeated, err := a.Import(ctx, source, changes)
			if err != nil || repeated.Checkpoint != imported {
				t.Fatal("exact import retry changed state", repeated, err)
			}
			wrongSource := source
			wrongSource.SourceHead = strings.Repeat("8", 64)
			if _, err := a.Import(ctx, wrongSource, changes); !errors.Is(err, enterprise.ErrActivityConflict) {
				t.Fatal("mismatched source import accepted", err)
			}
			state, found, readStatus, err := a.Read(ctx, g1.Operation, "", imported)
			if err != nil || !found || readStatus.Checkpoint != imported || state.Accepted == nil || state.Accepted.InputDigest != r1.InputDigest || len(state.Conflicts) != 1 || state.Conflicts[0] != q1 {
				t.Fatal(state, found, readStatus, err)
			}
			if _, err := a.Commit(ctx, ActivityChange{Accepted: &r2}, imported); !errors.Is(err, enterprise.ErrActivityConflict) {
				t.Fatal("legacy-owned ID changed owner", err)
			}
			g3 := testActivityGrant(t, scope, now)
			live := ActivityChange{Grant: &g3}
			canceled, cancel := context.WithCancel(ctx)
			cancel()
			if _, err := a.Commit(canceled, live, imported); err == nil {
				t.Fatal("canceled mutation accepted")
			}
			if p, err := a.Checkpoint(ctx); err != nil || p != imported {
				t.Fatal("canceled mutation changed state", p, err)
			}
			// Independent handles compete for one exact immutable change.
			other, err := OpenConfiguredActivityAuthority(ctx, config, key, false)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { other.Close() })
			type result struct {
				checkpoint ActivityCheckpoint
				err        error
			}
			done := make(chan result, 2)
			for _, handle := range []*ActivityAuthority{a, other} {
				go func() {
					p, err := handle.Commit(ctx, live, imported)
					done <- result{p, err}
				}()
			}
			first, second := <-done, <-done
			if first.err != nil || second.err != nil || first.checkpoint != second.checkpoint || first.checkpoint.Sequence != imported.Sequence+1 {
				t.Fatal(first, second)
			}
			g3clone := g3
			g3clone.Operation = uuid.NewString()
			if _, err := a.Commit(ctx, ActivityChange{Grant: &g3clone}, first.checkpoint); !errors.Is(err, enterprise.ErrActivityConflict) {
				t.Fatal("duplicate event grant accepted", err)
			}
			r3 := testActivityRecord(t, g3, now, "success", false)
			confirmed, err := a.Commit(ctx, ActivityChange{Accepted: &r3}, first.checkpoint)
			if err != nil || confirmed.Sequence != 8 {
				t.Fatal(confirmed, err)
			}
			if replay, err := other.Commit(ctx, ActivityChange{Accepted: &r3}, imported); err != nil || replay != confirmed {
				t.Fatal("ambiguous-commit retry changed receipt", replay, err)
			}
			if p, err := other.ConfirmChange(ctx, ActivityChange{Accepted: &r3}, first.checkpoint, confirmed); err != nil || p != confirmed {
				t.Fatal("independent exact committed change", err)
			}
			if _, err := other.ConfirmChange(ctx, live, first.checkpoint, confirmed); !errors.Is(err, ErrActivityAuthority) {
				t.Fatal("unrelated prior mutation satisfied confirmation", err)
			}
			if _, err := other.Import(ctx, source, changes); !errors.Is(err, enterprise.ErrActivityConflict) {
				t.Fatal("live authority overwritten by import", err)
			}
			if actual, err := VerifyConfiguredActivityAuthority(ctx, config, key, genesis, imported, confirmed); err != nil || actual.Checkpoint != confirmed {
				t.Fatal("independent signed verification", actual, err)
			}
			olderConfig := activityTestConfig(t, identity)
			older, err := OpenConfiguredActivityAuthority(ctx, olderConfig, key, true)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { older.Close() })
			oldStatus, err := older.Import(ctx, source, changes)
			if err != nil || oldStatus.Checkpoint != imported {
				t.Fatal("coherent older restore fixture", oldStatus, err)
			}
			if _, err := VerifyConfiguredActivityAuthority(ctx, olderConfig, key, confirmed); !errors.Is(err, ErrActivityAuthority) {
				t.Fatal("old coherent authority accepted after later confirmation", err)
			}
			if _, err := a.db.ExecContext(ctx, `UPDATE regional_activity_entries SET entry_key='unexpected' WHERE sequence=1`); err != nil {
				t.Fatal(err)
			}
			if _, _, _, err := a.Read(ctx, "", g3.EventID, confirmed); !errors.Is(err, ErrActivityAuthority) {
				t.Fatal("modified historical index was accepted", err)
			}
		})
	}
}
