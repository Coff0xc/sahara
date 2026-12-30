package store

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestRetentionProtectsSignedEvidenceWhenProjectionMissing(t *testing.T) {
	for _, mode := range []string{"automatic", "online", "archived"} {
		for _, state := range []string{"pending", "approved"} {
			t.Run(mode+"/"+state, func(t *testing.T) {
				s, _, batch := readRetentionFixture(t)
				ctx := t.Context()
				eventID := batch.Outcomes[0].EventID
				var sessionID string
				if err := s.DB.QueryRow("SELECT session_id FROM events WHERE id=?", eventID).Scan(&sessionID); err != nil {
					t.Fatal(err)
				}
				requester := WithActor(ctx, "operator:retention-reader", "evidence", "retention-reader-ref")
				reviewer := WithActor(ctx, "operator:retention-reviewer", "approver", "retention-review-ref")
				item, err := s.RequestEvidenceAccess(requester, AccessInput{Resource: "session", Object: sessionID, Reason: "integrity_check"}, time.Now().UTC())
				if err != nil {
					t.Fatal(err)
				}
				if state == "approved" {
					item, err = s.DecideEvidence(reviewer, item.ID, "approve", item.Version, time.Now().UTC())
					if err != nil {
						t.Fatal(err)
					}
				}
				at := time.Now().UTC()
				if plan, err := RetentionPlan(ctx, s.DB, at, 7); err != nil || plan["events"]+plan["event_evidence"]+plan["swarm_read_results"] != 0 {
					t.Fatal("ordinary signed hold was not protected", plan, err)
				}
				// Simulate an incomplete restore of the short-lived projection in
				// this independently isolated test database. Its signed request
				// and decision receipts remain intact.
				searchExec(t, s, "DELETE FROM evidence_access_requests WHERE id=?", item.ID)
				if preview, err := s.PreviewRetentionBoundary(ctx, at, 7, 64, false); !errors.Is(err, ErrEvidenceAuthority) || preview.ScopeVerified {
					t.Fatal("online preview accepted incomplete signed protection", err)
				}
				if _, err := VerifiedRetentionPlan(ctx, s.DB, string(s.AuditKey), at, 7); !errors.Is(err, ErrEvidenceAuthority) {
					t.Fatal("archive preview accepted incomplete signed protection", err)
				}
				var removed int64
				var refusal error
				switch mode {
				case "automatic":
					var count int
					count, refusal = s.Prune(ctx, 7)
					removed = int64(count)
				case "online":
					var result OnlineRetentionResult
					result, refusal = s.PruneOnline(ctx, at, 7, 64, 16)
					removed = result.RemovedEvents
				case "archived":
					plan, err := RetentionPlan(ctx, s.DB, at, 7)
					if err != nil {
						t.Fatal(err)
					}
					refusal = s.Write(ctx, func(tx *sql.Tx) error {
						result, err := s.PruneArchived(ctx, tx, at, 7, plan, strings.Repeat("a", 64))
						removed = result["events"]
						return err
					})
				}
				var events, evidence, results int
				if err := s.DB.QueryRow(`SELECT (SELECT count(*) FROM events WHERE id=?1), (SELECT count(*) FROM event_evidence WHERE event_id=?1),(SELECT count(*) FROM swarm_read_results WHERE event_id=?1)`, eventID).Scan(&events, &evidence, &results); err != nil {
					t.Fatal(err)
				}
				if !errors.Is(refusal, ErrEvidenceAuthority) || removed != 0 || events != 1 || evidence != 1 || results != 1 {
					t.Fatalf("signed evidence not preserved: mode=%s state=%s removed=%d events=%d evidence=%d results=%d err=%v", mode, state, removed, events, evidence, results, refusal)
				}
				searchExec(t, s, "INSERT INTO evidence_access_requests ("+evidenceFields+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?)", item.ID, item.Requester, item.Reference, item.Resource, item.Object, item.Reason, item.State, item.Requested, item.Expires, item.Decided, item.Reviewer, item.Version)
				if plan, err := VerifiedRetentionPlan(ctx, s.DB, string(s.AuditKey), at, 7); err != nil || plan["events"] != 0 {
					t.Fatal("signed projection recovery", plan, err)
				}
				if n, err := s.Prune(ctx, 7); err != nil || n != 0 {
					t.Fatal("restored signed protection", n, err)
				}
				decision := "reject"
				if state == "approved" {
					decision = "revoke"
				}
				if _, err := s.DecideEvidence(reviewer, item.ID, decision, item.Version, time.Now().UTC()); err != nil {
					t.Fatal(err)
				}
				if result, err := s.PruneOnline(ctx, time.Now().UTC(), 7, 64, 16); err != nil || result.RemovedEvents != 1 || !result.Complete {
					t.Fatal("legitimately released evidence", result, err)
				}
				if ok, err := s.VerifyAudit(ctx); err != nil || !ok {
					t.Fatal("audit after refusing and releasing protection", err)
				}
			})
		}
	}
}

func TestRetentionSignedProtectionScopeAndExpiry(t *testing.T) {
	s, session := searchFixture(t)
	ctx, at := t.Context(), time.Now().UTC().Truncate(time.Second)
	eventID := searchInsert(t, s, session, 1, 1)
	sshID, agentID := uuid.NewString(), uuid.NewString()
	searchExec(t, s, `INSERT INTO event_evidence VALUES(?,'node-01','fixture-sealed','ref')`, eventID)
	searchExec(t, s, `INSERT INTO ssh_connections VALUES(?,'node-01','s','k','peer','source',1)`, sshID)
	searchExec(t, s, `INSERT INTO ssh_lifecycle VALUES(?,?,'closed',1,1,'{}','fixture-sealed','fingerprint')`, uuid.NewString(), sshID)
	searchExec(t, s, `INSERT INTO agent_events VALUES (?,'node-01','a','p','e','action','r','s',0,0,'','[]','fixture-sealed',1)`, agentID)
	reader := WithActor(ctx, "operator:retention-reader", "evidence", "reader-reference")
	reviewer := WithActor(ctx, "operator:retention-reviewer", "approver", "reviewer-reference")
	for _, input := range []AccessInput{
		{Resource: "source", Object: session, Reason: "triage"},
		{Resource: "ssh", Object: sshID, Reason: "triage"},
		{Resource: "agent", Object: agentID, Reason: "triage"},
		{Resource: "ai", Object: uuid.NewString(), Reason: "triage"},
	} {
		grant, err := s.RequestEvidenceAccess(reader, input, at)
		if err != nil {
			t.Fatal(err)
		}
		grant, err = s.DecideEvidence(reviewer, grant.ID, "approve", grant.Version, at)
		if err != nil {
			t.Fatal(err)
		}
		if input.Resource == "ai" {
			// The independently held AI journal has no deletion rule in this
			// database. Its missing approval row is not a local evidence hold.
			searchExec(t, s, "DELETE FROM evidence_access_requests WHERE id=?", grant.ID)
			if n, err := s.Prune(ctx, 7); err != nil || n != 0 {
				t.Fatal("independent AI domain affected local hold", n, err)
			}
			continue
		}
		searchExec(t, s, "UPDATE evidence_access_requests SET expires=? WHERE id=?", grant.Expires-1, grant.ID)
		if _, err := s.Prune(ctx, 7); !errors.Is(err, ErrEvidenceAuthority) {
			t.Fatal("altered local hold accepted", input.Resource, err)
		}
		searchExec(t, s, "UPDATE evidence_access_requests SET expires=? WHERE id=?", grant.Expires, grant.ID)
	}
	for _, table := range []string{"events", "event_evidence", "ssh_connections", "ssh_lifecycle", "agent_events"} {
		var n int
		if err := s.DB.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil || n != 1 {
			t.Fatal("protected row lost", table, n, err)
		}
	}
	if result, err := s.PruneOnline(ctx, at.Add(20*time.Minute), 7, 64, 16); err != nil || !result.Complete || result.RemovedEvents != 1 {
		t.Fatal("complete local expiry", result, err)
	}
	for _, table := range []string{"events", "event_evidence", "ssh_connections", "ssh_lifecycle", "agent_events"} {
		var n int
		if err := s.DB.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil || n != 0 {
			t.Fatal("expired row retained", table, n, err)
		}
	}
}
