package defensereview

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/Coff0xc/sahara/internal/casework"
)

func TestInboxRejectsUntrustedFilesAndResumesAfterRestart(t *testing.T) {
	ctx := t.Context()
	site, key := testKeys(t)
	public, auditor := testKeys(t)
	q, err := OpenQueue(ctx, filepath.Join(t.TempDir(), "queue.db"), "northwind", site, public, true)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	root := t.TempDir()
	publish := func(name string, b casework.Bundle) {
		t.Helper()
		data, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		tmp := filepath.Join(root, "pending")
		if err := os.WriteFile(tmp, data, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	b := signedFixture(t, site, key, true)
	publish("good.json", b)
	publish("untrusted.json", signedFixture(t, public, auditor, true))
	link := filepath.Join(root, "link.json")
	if err := os.Symlink("good.json", link); err != nil {
		// Creating symlinks can require a separate privilege on Windows.
		if runtime.GOOS != "windows" {
			t.Fatal(err)
		}
		if err := os.Mkdir(link, 0700); err != nil {
			t.Fatal(err)
		}
	}
	in, err := OpenInbox(root)
	if err != nil {
		t.Fatal(err)
	}
	first, err := in.Scan(ctx, q)
	if err != nil || len(first.Tasks) != 1 || first.Rejected != 2 {
		t.Fatal(first, err)
	}
	if next, err := in.Scan(ctx, q); err != nil || len(next.Tasks) != 0 || next.Rejected != 2 {
		t.Fatal(next, err)
	}
	for _, role := range roles[:5] {
		completeRole(t, q, role)
	}
	if ok, err := q.WorkOnce(ctx, "auditor", auditor); !ok || err != nil {
		t.Fatal(err)
	}
	if err := in.Close(); err != nil {
		t.Fatal(err)
	}
	in, err = OpenInbox(root)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	next, err := in.Scan(ctx, q)
	if err != nil || len(next.Tasks) != 1 || next.Tasks[0] != first.Tasks[0] {
		t.Fatal(next, err)
	}
	s, err := q.Status(ctx, first.Tasks[0])
	if err != nil || s.State != "cleared_for_offline_regression" {
		t.Fatal(s, err)
	}
	publish("good.json", signedFixture(t, site, key, false))
	if changed, err := in.Scan(ctx, q); err != nil || len(changed.Tasks) != 1 || changed.Tasks[0] == s.ID {
		t.Fatal(changed, err)
	}
}
