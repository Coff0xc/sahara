package engine

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/agentmark"
	"github.com/Coff0xc/sahara/internal/store"
)

func TestBehaviorChainRequiresOrderedRetainedEvents(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "control.db"), strings.Repeat("x", 48))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.DB.BeginTx(ctx, &sql.TxOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.Exec("CREATE TEMP TABLE events(session_id TEXT,seq INTEGER,signals TEXT)"); err != nil {
		t.Fatal(err)
	}
	insert := func(seq int, id string, signals ...string) {
		raw, _ := json.Marshal(signals)
		if _, err := tx.Exec("INSERT INTO temp.events VALUES (?,?,?)", id, seq, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	check := func(seq int, want string) {
		got, err := behaviorChain(ctx, tx, "a", seq, []string{"job_matched"})
		if err != nil || got != want {
			t.Fatalf("seq %d got %q want %q: %v", seq, got, want, err)
		}
	}
	insert(1, "a", "job_listed")
	insert(2, "b", "job_changed")
	check(3, "")
	insert(3, "a", "job_changed")
	check(4, "")
	insert(2, "a", "sensitive_path")
	check(4, agentmark.Adapt)
	insert(4, "a", "job_offered")
	check(5, "")
	insert(5, "a", "job_listed", "job_changed")
	check(6, "")
	insert(6, "a", "job_listed")
	insert(7, "a", "job_changed")
	for i := 8; i <= 37; i++ {
		insert(i, "a", "sensitive_path")
	}
	check(38, "")
}
