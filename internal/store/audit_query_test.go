package store

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/canonical"
)

func TestAuditReviewCanonicalParity(t *testing.T) {
	var buf bytes.Buffer
	for _, at := range []float64{0, 1, 1.0e-6, 1.23e16, 1798652163.01321} {
		for _, body := range []string{"{}", "\x00\x1a\r\n\b\f\t\"\\<>&\u2028汉字💬", string([]byte{0xfd, 0xfe}), strings.Repeat("abcdef", 1024)} {
			original, err := canonical.Marshal([]any{111, at, "sample", body, "prev"})
			if err != nil || canonical.AuditMessage(&buf, 111, at, "sample", body, "prev") != nil || !bytes.Equal(buf.Bytes(), original) {
				t.Fatal("changed audit encoding")
			}
		}
	}
}

func TestAuditReviewProjectionAndSnapshot(t *testing.T) {
	s := managementFixture(t)
	ctx := WithActor(t.Context(), "operator:alice", "auditor", "sensitive-ref")
	const call = "1c959e8e-5e70-4093-a84c-d8c17b48812b"
	insert := func(action string, d map[string]any) {
		t.Helper()
		if err := s.Write(ctx, func(tx *sql.Tx) error { return s.Audit(ctx, tx, action, d) }); err != nil {
			t.Fatal(err)
		}
	}
	insert("scene_generated", map[string]any{"plan": map[string]any{
		"call_id": call, "scene": map[string]any{"version": 17}, "based_on_version": 9,
		"committed_hour": map[string][3]int{"manufacturing": {2, 1, 0}, "support": {1, 0, 1}, "private": {999, 0, 0}},
		"review_hour":    map[string][3]int{"manufacturing": {1, 0, 0}},
	}})
	state := map[string]any{"active": map[string]any{"version": 9}, "revision": 17, "last_attempt": map[string]any{"call_id": call}}
	insert("scene_state", map[string]any{"state": state, "change": "preview"})
	insert("scene_state", map[string]any{"state": state, "change": "operator"})
	insert("scene_state", map[string]any{"state": state, "change": "generation_failed"})
	insert("operator_denied", map[string]any{"route": "sensitive", "node_id": "edge-01"})
	insert("model_call", map[string]any{"result": "failure", "reason": "timeout", "call_id": call, "prompt": "sensitive"})
	insert("model_call_reserved", map[string]any{"call_id": call})
	insert("evidence_accessed", map[string]any{"result": "success", "session_id": "sensitive"})
	query := func(q AuditReview, want int) AuditPage {
		t.Helper()
		p, err := s.AuditPage(ctx, AuditQuery{Review: &q, Limit: 50, Actor: "operator:alice"})
		raw, _ := json.Marshal(p)
		if err != nil || !p.Valid || len(p.Items) != want || strings.Contains(string(raw), "sensitive") {
			t.Fatal("projection", q, want, len(p.Items), err)
		}
		return p
	}
	if query(AuditReview{Result: "failure"}, 2).Items[0]["reason"] != "timeout" {
		t.Fatal("reason missing")
	}
	query(AuditReview{Result: "recorded"}, 1)
	query(AuditReview{Result: "pending"}, 1)
	query(AuditReview{Result: "denied"}, 1)
	query(AuditReview{CallID: call}, 5)
	query(AuditReview{SceneVersion: 9}, 1)
	p := query(AuditReview{SceneVersion: 17}, 2)
	if p.Items[1]["committed_hour"] != ([3]int{3, 1, 1}) || p.Items[1]["review_hour"] != ([3]int{1, 0, 0}) {
		t.Fatal("feedback projection")
	}
	query(AuditReview{ID: p.HeadID}, 1)
	first, err := s.AuditPage(ctx, AuditQuery{Limit: 2, Review: &AuditReview{}})
	if err != nil || first.NextBefore == 0 || first.Snapshot == "" {
		t.Fatal(err)
	}
	insert("operator_denied", map[string]any{})
	second, err := s.AuditPage(ctx, AuditQuery{Limit: 2, Before: first.NextBefore, Review: &AuditReview{Snapshot: first.Snapshot}})
	if err != nil || second.Snapshot != first.Snapshot || second.HeadID != first.HeadID+1 || second.Items[0]["id"] != first.HeadID-2 {
		t.Fatal("next page", err)
	}
	back, err := s.AuditPage(ctx, AuditQuery{Limit: 2, Review: &AuditReview{Snapshot: first.Snapshot}})
	if err != nil || back.Items[0]["id"] != first.HeadID {
		t.Fatal("return to pinned page", err)
	}
	if _, err = s.AuditPage(ctx, AuditQuery{Limit: 2, Review: &AuditReview{Snapshot: "1." + strings.Repeat("0", 64)}}); !errors.Is(err, ErrAuditSnapshot) {
		t.Fatal("checkpoint mismatch", err)
	}
	if _, err = s.DB.Exec("UPDATE audit SET detail='{}' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	bad, err := s.AuditPage(ctx, AuditQuery{Limit: 1, Review: &AuditReview{Result: "denied"}})
	if err != nil || bad.Valid || len(bad.Items) != 0 || bad.Snapshot != "" {
		t.Fatal("untrusted result", err)
	}
}

func TestAuditReviewReleaseAndRead(t *testing.T) {
	s, key, b := readRetentionFixture(t)
	if n, err := s.StoreSwarmReads(t.Context(), "", "node-01", key, b); err != nil || n != 0 {
		t.Fatal("replay", err)
	}
	p, err := s.AuditPage(t.Context(), AuditQuery{Limit: 10, Review: &AuditReview{Release: 1}})
	if err != nil || !p.Valid || len(p.Items) != 2 || p.Items[0]["action"] != "swarm_reads_recorded" || p.Items[1]["action"] != "swarm_published" || p.Items[1]["nodes"] != int64(1) {
		t.Fatal("missing release or confirmed receipt", err, p.Items)
	}
}

func TestAuditReviewLegacyIndexes(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "private", "store.db")
	open := func() *Store {
		s, err := Open(ctx, path, strings.Repeat("s", 48))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	if _, err := s.DB.Exec("DROP INDEX audit_by_action"); err != nil {
		t.Fatal(err)
	}
	if CheckControlUpgradeLayout(ctx, s.DB, SchemaVersion) == nil {
		t.Fatal("partial index set accepted")
	}
	if _, err := s.DB.Exec("DROP INDEX audit_by_actor;DROP INDEX audit_by_time"); err != nil {
		t.Fatal(err)
	}
	if err := CheckControlUpgradeLayout(ctx, s.DB, SchemaVersion); err != nil {
		t.Fatal("legacy layout", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	defer s.Close()
	var n int
	if err := s.DB.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name IN ('audit_by_actor','audit_by_action','audit_by_time')").Scan(&n); err != nil || n != 3 {
		t.Fatal("index rebuild", err, n)
	}
	if err := CheckControlUpgradeLayout(ctx, s.DB, SchemaVersion); err != nil {
		t.Fatal("new layout", err)
	}
}
