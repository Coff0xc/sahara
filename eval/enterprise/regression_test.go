package main

import (
	"bytes"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/store"
)

func regressionSite(t *testing.T, pair []enterprise.RegressionMaterial) *store.Store {
	t.Helper()
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "control.db"), strings.Repeat("s", 48))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err = db.EnsureRegressions(ctx); err != nil {
		t.Fatal(err)
	}
	err = db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO nodes(id,label,token_hash,persona_seed,version,created,revoked,evidence_key)
        VALUES('node-01','synthetic','synthetic','synthetic',1,0,0,'')`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	b := pair[0].Delivery.Views[0].Scope
	change := enterprise.DirectoryChange{Operation: "bind", Approval: "synthetic", Assignments: []enterprise.Assignment{{Node: "node-01", Generation: 1, Zone: "business"}}}
	dry, err := db.Inventory(ctx, b, &change, false)
	if err != nil {
		t.Fatal(err)
	}
	change.Digest = dry.Digest
	if _, err := db.Inventory(ctx, b, &change, true); err != nil {
		t.Fatal(err)
	}
	err = db.Write(ctx, func(tx *sql.Tx) error {
		for _, item := range pair {
			for _, bundle := range []casework.Bundle{item.Delivery.Bundles[0], item.Control} {
				row := bundle.Snapshot.Case
				session := ""
				for _, f := range bundle.Snapshot.Facts {
					if f.ID == row.Anchor {
						session = f.Session
					}
				}
				if session == "" {
					return enterprise.ErrRegression
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO sessions(id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets)
        VALUES(?,'node-01-http',?,'synthetic','http',1,5,1,'observed',0,'unknown','[]','synthetic','synthetic','[]')`, session, session); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
        VALUES(?,?,1,?,'projects','GET','[]','observed',0,'{}')`, row.Anchor, session, row.Created/1000); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO investigation_cases(id,anchor_event,anchor_session,revision,created_ms) VALUES(?,?,?,?,?)`, row.ID, row.Anchor, session, row.Revision, row.Created); err != nil {
					return err
				}
			}
			raw, err := json.Marshal(map[string]any{"case": item.Control, "report": item.Run})
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO defense_regressions(id,case_id,revision,record) VALUES(?,?,?,?)`, item.Run.ID, item.Run.CaseID, item.Run.Revision, string(raw)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func TestRegressionCLIAndCurrentRevisions(t *testing.T) {
	var out bytes.Buffer
	if runRegression([]string{"freeze"}, nil, &out) != 0 {
		t.Fatal("freeze")
	}
	raw := bytes.Clone(out.Bytes())
	var baseline enterprise.RegressionBaseline
	if json.Unmarshal(raw, &baseline) != nil || len(baseline.Items) != 12 {
		t.Fatal("parse")
	}
	args := []string{"verify", baseline.SHA, baseline.Site, baseline.Review}
	out.Reset()
	if code := runRegression(args, bytes.NewReader(raw), &out); code != 0 {
		t.Fatalf("offline check exit=%d", code)
	}
	var offline enterprise.RegressionReport
	if json.Unmarshal(out.Bytes(), &offline) != nil || offline.Current || !offline.Pass || offline.Authorized {
		t.Fatal("offline claim")
	}
	for _, bad := range [][]byte{append(bytes.Clone(raw), raw...), bytes.Replace(raw, []byte("plan_sha256"), []byte("PLAN_SHA256"), 1), bytes.Replace(raw, []byte(baseline.Site), []byte(baseline.Review), 1)} {
		out.Reset()
		if runRegression(args, bytes.NewReader(bad), &out) != 2 || out.Len() != 0 {
			t.Fatal("bad archive accepted")
		}
	}
	site, _ := hex.DecodeString(baseline.Site)
	reviewer, _ := hex.DecodeString(baseline.Review)
	trust := enterprise.RegressionTrust{PlanSHA: baseline.SHA, Site: site, Reviewer: reviewer}
	sources := map[enterprise.Binding]enterprise.RegressionSource{}
	for i := 0; i < len(baseline.Items); i += 2 {
		sources[baseline.Items[i].Delivery.Views[0].Scope] = regressionSite(t, baseline.Items[i:i+2])
	}
	check := func() enterprise.RegressionReport {
		t.Helper()
		result, err := enterprise.CheckRegression(t.Context(), baseline, trust, enterprise.RegressionClock(), sources)
		if err != nil || result.Authorized {
			t.Fatal("gate", err)
		}
		return result
	}
	if current := check(); !current.Pass || !current.Current || current.Purchase != 6 || current.Artifact != 6 || current.Blocked != 0 {
		t.Fatal("trusted stores", current)
	}
	first := baseline.Items[0]
	binding := first.Delivery.Views[0].Scope
	db := sources[binding].(*store.Store)
	sources[binding] = sources[baseline.Items[2].Delivery.Views[0].Scope]
	if wrong := check(); wrong.Pass || wrong.Current || wrong.Items[0].Status != "current_unavailable" {
		t.Fatal("foreign site passed")
	}
	sources[binding] = db
	// Use the existing review transaction and optimistic revision checks.
	// The original bundle and pinned offline plan remain unchanged.
	c := first.Delivery.Bundles[0].Snapshot.Case
	input := store.CaseReviewInput{Operation: "00000000-0000-4000-8000-000000000039", Expected: c.Revision, Action: "associate", Reason: "material_overlap", Event: first.Control.Snapshot.Case.Anchor}
	receipt, err := db.ReviewCase(t.Context(), c.ID, input)
	if err != nil || receipt.Revision != 2 {
		t.Fatal("revision change", err)
	}
	drift := check()
	if drift.Pass || drift.Current || drift.Blocked != 2 || drift.Items[0].Status != "revision_drift" || drift.Items[2].Status != "unchanged" {
		t.Fatal("drift", drift)
	}
	withdrawal, err := db.ReviewCase(t.Context(), c.ID, store.CaseReviewInput{Operation: "00000000-0000-4000-8000-000000000040", Expected: receipt.Revision, Action: "withdraw", Reason: "independent_activity", Withdraws: receipt.ID})
	if err != nil || withdrawal.Revision != 3 {
		t.Fatal("withdrawal", err)
	}
	if keep := check(); keep.Pass || keep.Items[0].Status != "revision_drift" {
		t.Fatal("withdrawal reinstated stale acceptance")
	}
	saved, err := json.Marshal(baseline)
	if err != nil || !bytes.Equal(saved, bytes.TrimSpace(raw)) {
		t.Fatal("frozen record modified")
	}
	t.Logf("simulated local SQLite sites=%d signed_purchase=%d signed_build=%d unchanged_after_drift=%d blocked_pair=%d", len(sources), offline.Purchase, offline.Artifact, drift.Purchase+drift.Artifact, drift.Blocked)
}
