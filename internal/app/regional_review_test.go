package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/regional"
	"github.com/google/uuid"
)

func TestRegionalReviewAuthorityCLI(t *testing.T) {
	root, err := privatefile.MkdirTemp(t.TempDir(), "regional-review-")
	if err != nil {
		t.Fatal(err)
	}
	config := regional.ReviewConfig{ReviewIdentity: regional.ReviewIdentity{Format: regional.ReviewAuthorityFormat, ID: uuid.NewString(), Backend: regional.SQLite,
		Scope: enterprise.EventScope{Binding: enterprise.Binding{Tenant: "synthetic", Region: "asia", Site: "site-a", Residency: "local"}, Lineage: "recovery-a"}},
		SQLitePath: filepath.Join(root, "authority.db"), TrustDir: root}
	path := filepath.Join(root, "authority.json")
	raw, err := json.Marshal(config)
	if err != nil || privatefile.WriteExclusive(path, raw) != nil {
		t.Fatal("config fixture")
	}
	key := strings.Repeat("a", 48)
	t.Setenv("TRAP_AUDIT_KEY", key)
	run := func(operation, head string, ok bool) regional.ReviewCheckpoint {
		t.Helper()
		args := []string{"regional-review", operation, "--config", path}
		if head != "" {
			args = append(args, "--expect-head", head)
		}
		var out, logs bytes.Buffer
		err := Run(t.Context(), args, &out, &logs)
		if (err == nil) != ok || !ok && out.Len() != 0 || strings.Contains(out.String()+logs.String(), key) {
			t.Fatal("command result", err)
		}
		var checkpoint regional.ReviewCheckpoint
		if ok && (json.Unmarshal(out.Bytes(), &checkpoint) != nil || checkpoint.Sequence != 0 || checkpoint.ID != config.ID || checkpoint.Head == "") {
			t.Fatal("checkpoint")
		}
		return checkpoint
	}
	run("verify", "", false)
	if _, err := os.Stat(config.SQLitePath); !os.IsNotExist(err) {
		t.Fatal("read-only verification initialized authority")
	}
	first := run("init", "", true)
	before, err := os.ReadFile(config.SQLitePath)
	if err != nil {
		t.Fatal(err)
	}
	if checked := run("verify", first.Head, true); checked != first {
		t.Fatal("external checkpoint differs")
	}
	run("verify", strings.Repeat("0", 64), false)
	after, err := os.ReadFile(config.SQLitePath)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("verification modified authority")
	}
}
