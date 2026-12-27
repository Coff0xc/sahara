package backup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

func TestRehearsalReceipt(t *testing.T) {
	root, err := privatefile.MkdirTemp(t.TempDir(), "state-")
	if err != nil {
		t.Fatal(err)
	}
	key := strings.Repeat("k", 48)
	now := time.Now().UTC()
	if got := LastRehearsal(root, key, now); got.State != "unreported" || got.VerifiedAt != 0 {
		t.Fatal(got)
	}
	for _, stamp := range []time.Time{now.Add(-time.Hour), now} {
		if err := RecordRehearsal(root, key, stamp); err != nil {
			t.Fatal(err)
		}
		if got := LastRehearsal(root, key, now); got.State != "recorded" || got.VerifiedAt != stamp.Unix() {
			t.Fatal(got)
		}
	}
	if got := LastRehearsal(root, strings.Repeat("w", 48), now); got.State != "unknown" || got.VerifiedAt != 0 {
		t.Fatal(got)
	}
	if got := LastRehearsal(root, key, now.Add(-time.Minute)); got.State != "unknown" {
		t.Fatal(got)
	}
	if err := os.WriteFile(filepath.Join(root, receiptName), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := LastRehearsal(root, key, now); got.State != "unknown" {
		t.Fatal(got)
	}
}
