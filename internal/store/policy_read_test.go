package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/model"
)

func TestPolicyReadsUseWriterOnlyForExpiry(t *testing.T) {
	ctx := context.Background()
	s, err := OpenWriter(ctx, filepath.Join(t.TempDir(), "main.db"), strings.Repeat("a", 48), filepath.Join(t.TempDir(), "replica.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	change := model.PolicyChange{ExpectedVersion: 1, Mode: "adaptive", SamplePercent: 100, TTLSeconds: 300}
	active, ok, err := s.ChangePolicy(ctx, change, "")
	if err != nil || !ok {
		t.Fatal("policy setup", err)
	}
	before := s.WriteWait().Starts
	got, err := s.Policy(ctx, "edge-01")
	if err != nil || got.Version != active.Version || got.Mode != "adaptive" || s.WriteWait().Starts != before {
		t.Fatalf("active policy read took write path: %+v %v", got, err)
	}
	if err = s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE policy SET value=json_set(value,'$.expires_at',1) WHERE id=1`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	before = s.WriteWait().Starts
	for range 2 {
		got, err = s.Policy(ctx, "")
		if err != nil || got.Version != active.Version+1 || got.Mode != "observe" {
			t.Fatalf("expired policy: %+v %v", got, err)
		}
	}
	var audit int
	err = s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM audit WHERE action='policy_expired'").Scan(&audit)
	if err != nil || audit != 1 || s.WriteWait().Starts-before != 1 {
		t.Fatalf("expiry writes or audit duplicated: %d %v", audit, err)
	}
}

func TestPreparedIngestPolicyStaysScopedAcrossReuse(t *testing.T) {
	ctx := t.Context()
	s := seedCredentials(t)
	change := model.PolicyChange{ExpectedVersion: 1, Mode: "adaptive", SamplePercent: 100, TTLSeconds: 300}
	if _, ok, err := s.ChangePolicy(ctx, change, "edge-01"); err != nil || !ok {
		t.Fatal("policy setup", err)
	}
	for _, node := range []string{"edge-01", "", "edge-02", "edge-01"} {
		wantScoped := node == "edge-01"
		policy, scoped, err := s.PolicyWithOverride(ctx, node)
		if err != nil || scoped != wantScoped || (policy.Mode == "adaptive") != wantScoped {
			t.Fatalf("node %q: scoped=%v policy=%+v err=%v", node, scoped, policy, err)
		}
		if err := s.Ingest(ctx, func(tx *sql.Tx) error {
			got, err := s.PolicyTx(ctx, tx, node)
			if err == nil && (got.Mode != policy.Mode || got.Version != policy.Version) {
				t.Errorf("ingest read crossed scopes for %q: %+v", node, got)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
}
