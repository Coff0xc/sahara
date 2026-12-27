package serviceaccount

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

func TestLifetimesAndRecordIntegrity(t *testing.T) {
	now := time.Unix(1800000000, 0)
	root := t.TempDir()
	r := Registry{StateDir: filepath.Join(root, "hub"), AuditKey: strings.Repeat("k", 48)}
	if err := privatefile.Mkdir(r.StateDir); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(root, "monitor.token")
	if _, err := r.Issue("monitor-1", Monitor, output, time.Hour, now); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	token := strings.TrimSpace(string(raw))
	if _, err := privatefile.StatRegular(output); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		delta time.Duration
		role  string
		valid bool
	}{
		{-time.Second, Monitor, false}, {0, Monitor, true}, {time.Minute, SIEM, false}, {time.Hour - time.Second, Monitor, true}, {time.Hour, Monitor, false},
	} {
		if _, ok := r.Authenticate(token, c.role, now.Add(c.delta)); ok != c.valid {
			t.Fatalf("incorrect role/time result: %+v", c)
		}
	}
	if _, err := r.Issue("monitor-2", Monitor, output, time.Hour, now); err == nil {
		t.Fatal("replaced output")
	}
	if _, err := r.Issue("monitor-1", Monitor, output+"2", time.Hour, now); err == nil {
		t.Fatal("replaced account")
	}
	if _, err := r.Issue("bad", "admin", output+"3", time.Hour, now); err == nil {
		t.Fatal("unexpected role")
	}
	list, err := r.List(now.Add(time.Hour))
	if err != nil || len(list) != 1 || list[0].Status != "expired" {
		t.Fatal("expired status", err)
	}
	path := r.path("monitor-1")
	record, err := os.ReadFile(path)
	if err != nil || bytes.Contains(record, []byte(token)) {
		t.Fatal("stored raw client token", err)
	}
	if err := os.WriteFile(path, bytes.Replace(record, []byte(`"role":"monitor"`), []byte(`"role":"siem"`), 1), 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Authenticate(token, SIEM, now); ok {
		t.Fatal("accepted modified account")
	}
	if _, err := r.List(now); err == nil {
		t.Fatal("reported invalid registry as valid")
	}
}
