package decoyjournal

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/Coff0xc/sahara/internal/fernet"
	"github.com/Coff0xc/sahara/internal/privatefile"
)

func transferKeys(t *testing.T, pass string) (*age.ScryptRecipient, *age.ScryptIdentity) {
	t.Helper()
	recipient, err := age.NewScryptRecipient(pass)
	if err != nil {
		t.Fatal(err)
	}
	recipient.SetWorkFactor(10) // Synthetic package tests only. CLI uses the site's work factor.
	identity, err := age.NewScryptIdentity(pass)
	if err != nil {
		t.Fatal(err)
	}
	identity.SetMaxWorkFactor(10)
	return recipient, identity
}

func transferFixture(t *testing.T, capacity int) (*Journal, string, string) {
	t.Helper()
	dir, err := privatefile.MkdirTemp(t.TempDir(), "journal")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "ai-events.db")
	key, err := fernet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	j, err := Open(path, key, capacity)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { j.Close() })
	return j, path, key
}

func TestTransferStoppedLeaseAndLegacyReaders(t *testing.T) {
	ctx := t.Context()
	j, path, key := transferFixture(t, 10)
	if err := j.Record(ctx, sample()); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenStopped(path, key); !errors.Is(err, ErrBusy) {
		t.Fatal("active writer not excluded", err)
	}
	ro, err := ReadOnly(path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if err = ro.Backup(ctx, filepath.Join(filepath.Dir(path), "live-copy.db")); err != nil {
		t.Fatal("regular online backup blocked", err)
	}
	if n, err := ro.Verify(ctx); err != nil || n != 1 {
		t.Fatal("online verify blocked", err)
	}
	if j.Close() != nil {
		t.Fatal("writer shutdown")
	}
	source, err := OpenStopped(path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	if _, err := Open(path, key, 10); !errors.Is(err, ErrBusy) {
		t.Fatal("writer entered under maintenance", err)
	}
	if _, err := OpenStopped(path, key); !errors.Is(err, ErrBusy) {
		t.Fatal("second maintenance entered", err)
	}
	if runtime.GOOS != "windows" {
		other := filepath.Join(filepath.Dir(path), "second-journal.db")
		if _, err := Open(other, key, 10); !errors.Is(err, ErrBusy) {
			t.Fatal("lease did not protect new journal", err)
		}
		if _, err := os.Stat(other); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("busy writer left partial file")
		}
	}
	if err = source.Close(); err != nil {
		t.Fatal(err)
	}
	restarted, err := Open(path, key, 10)
	if err != nil {
		t.Fatal(err)
	}
	restarted.Close()
}

func TestTransferRoundtripInventoryAndRestart(t *testing.T) {
	ctx := t.Context()
	for _, n := range []int{0, 1, 1001} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			capacity := max(1, n)
			j, path, key := transferFixture(t, capacity)
			first := sample()
			for i := 0; i < n; i++ {
				event := first
				if i > 0 {
					event = sample()
				}
				if err := j.Record(ctx, event); err != nil {
					t.Fatal(err)
				}
			}
			if err := j.Close(); err != nil {
				t.Fatal(err)
			}
			source, err := OpenStopped(path, key)
			if err != nil {
				t.Fatal(err)
			}
			defer source.Close()
			recipient, identity := transferKeys(t, "test-transfer-only")
			var sealed bytes.Buffer
			info, err := source.Seal(ctx, &sealed, recipient)
			if err != nil || info.Events != n || info.Capacity != capacity || info.Sequence != int64(n) {
				t.Fatal(info, err)
			}
			for _, field := range []string{first.ScenarioID, first.EventID, first.PlacementID, first.CredentialID, first.PeerIP, first.Excerpt, first.UserAgent, key} {
				if bytes.Contains(sealed.Bytes(), []byte(field)) {
					t.Fatal("readable field in archive")
				}
			}
			check, err := VerifyTransfer(ctx, bytes.NewReader(sealed.Bytes()), key, identity, source)
			if err != nil || check != info {
				t.Fatal("source mismatch", err)
			}
			wrong, err := fernet.GenerateKey()
			if err != nil {
				t.Fatal(err)
			}
			if _, err = VerifyTransfer(ctx, bytes.NewReader(sealed.Bytes()), wrong, identity, nil); !errors.Is(err, ErrKeyMismatch) {
				t.Fatal("wrong evidence key", err)
			}
			dir, err := privatefile.MkdirTemp(t.TempDir(), "restore")
			if err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(dir, "ai-events.db")
			report, err := RestoreTransfer(ctx, bytes.NewReader(sealed.Bytes()), key, identity, target, capacity+3)
			if err != nil || report != info {
				t.Fatal("restore", err)
			}
			if _, err = RestoreTransfer(ctx, bytes.NewReader(sealed.Bytes()), key, identity, target, capacity+3); err == nil {
				t.Fatal("existing destination replaced")
			}
			restored, err := OpenStopped(target, key)
			if err != nil {
				t.Fatal(err)
			}
			defer restored.Close()
			if _, err = VerifyTransfer(ctx, bytes.NewReader(sealed.Bytes()), key, identity, restored); err != nil {
				t.Fatal(err)
			}
			if n > 0 && compareJournalRows(ctx, source.journal, restored.journal) != nil {
				t.Fatal("row or sequence mismatch")
			}
			if err = restored.Close(); err != nil {
				t.Fatal(err)
			}
			cur, err := Open(target, key, capacity+3)
			if err != nil {
				t.Fatal(err)
			}
			defer cur.Close()
			if n > 0 {
				if cur.Record(ctx, first) != nil {
					t.Fatal("retry conflict")
				}
				first.MessageCount++
				if !errors.Is(cur.Record(ctx, first), ErrConflict) {
					t.Fatal("changed retry accepted")
				}
			}
			if cur.Record(ctx, sample()) != nil {
				t.Fatal("writer did not restart")
			}
			var seq int
			if cur.db.QueryRow("SELECT max(seq) FROM journal_events").Scan(&seq) != nil || seq != n+1 {
				t.Fatal("sequence reset", seq)
			}
			if err = cur.Close(); err != nil {
				t.Fatal(err)
			}
			drift, err := OpenStopped(target, key)
			if err != nil {
				t.Fatal(err)
			}
			defer drift.Close()
			if _, err = VerifyTransfer(ctx, bytes.NewReader(sealed.Bytes()), key, identity, drift); !errors.Is(err, ErrIntegrity) {
				t.Fatal("stale checkpoint accepted")
			}
		})
	}
}

func TestTransferRejectsMalformedAndInterrupted(t *testing.T) {
	ctx := t.Context()
	recipient, identity := transferKeys(t, "test-only")
	_, wrong := transferKeys(t, "other")
	j, path, key := transferFixture(t, 12)
	if j.Record(ctx, sample()) != nil || j.Close() != nil {
		t.Fatal("fixture")
	}
	s, err := OpenStopped(path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var output bytes.Buffer
	if _, err = s.Seal(ctx, &output, recipient); err != nil {
		t.Fatal(err)
	}
	data := output.Bytes()
	// The archive passphrase alone cannot rewrite a capacity checkpoint.
	reader, err := age.Decrypt(bytes.NewReader(data), identity)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	for _, replacement := range []string{`"capacity":13`, `"capacity":null`, `"capacity":12,"extra":1`, `"capacity":12,"capacity":12`} {
		changed := bytes.Replace(body, []byte(`"capacity":12`), []byte(replacement), 1)
		var altered bytes.Buffer
		writer, e := age.Encrypt(&altered, recipient)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = writer.Write(changed); e != nil || writer.Close() != nil {
			t.Fatal("altered fixture")
		}
		if _, e = VerifyTransfer(ctx, &altered, key, identity, nil); !errors.Is(e, ErrIntegrity) {
			t.Fatal("changed inventory accepted", e)
		}
	}
	if _, err = VerifyTransfer(ctx, bytes.NewReader(data), key, wrong, nil); err == nil {
		t.Fatal("wrong archive key accepted")
	}
	damaged := bytes.Clone(data)
	damaged[len(damaged)-1] ^= 1
	for _, invalid := range [][]byte{nil, data[:len(data)-10], damaged, append(bytes.Clone(data), 0)} {
		if _, err = VerifyTransfer(ctx, bytes.NewReader(invalid), key, identity, nil); err == nil {
			t.Fatal("damaged archive verified")
		}
	}
	dir, err := privatefile.MkdirTemp(t.TempDir(), "restore")
	if err != nil {
		t.Fatal(err)
	}
	candidate := filepath.Join(dir, "ai-events.db")
	if _, err = RestoreTransfer(ctx, bytes.NewReader(data), key, identity, candidate, 10); !errors.Is(err, ErrMigrationCapacity) {
		t.Fatal("capacity shrink accepted", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = RestoreTransfer(canceled, bytes.NewReader(data), key, identity, candidate, 0); !errors.Is(err, context.Canceled) {
		t.Fatal("ignored cancellation", err)
	}
	if _, err = os.Stat(candidate); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unexpected restored file")
	}
	if _, err = s.Seal(ctx, brokenTransferSink{}, recipient); err == nil {
		t.Fatal("storage error ignored")
	}
	if s.Close() != nil {
		t.Fatal("close")
	}
	j, err = Open(path, key, 12)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = j.db.Exec("UPDATE journal_events SET received_at=?", time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	j.Close()
	drift, err := OpenStopped(path, key)
	if err != nil {
		t.Fatal(err)
	}
	defer drift.Close()
	if _, err = VerifyTransfer(ctx, bytes.NewReader(data), key, identity, drift); !errors.Is(err, ErrIntegrity) {
		t.Fatal("receipt timestamp drift not detected", err)
	}
}

type brokenTransferSink struct{}

func (brokenTransferSink) Write([]byte) (int, error) { return 0, io.ErrShortWrite }

func TestTransferRejectsUnknownSchemaAndMissingRow(t *testing.T) {
	for _, statement := range []string{"DELETE FROM journal_events WHERE seq=1", "UPDATE sqlite_sequence SET seq=200", "UPDATE journal_events SET sealed='broken'", "UPDATE journal_events SET received_at='invalid'", "CREATE TABLE unsupported(id INTEGER)", "UPDATE journal_meta SET version=2"} {
		j, path, key := transferFixture(t, 2)
		if j.Record(t.Context(), sample()) != nil || j.Record(t.Context(), sample()) != nil {
			t.Fatal("fixture")
		}
		if _, err := j.db.Exec(statement); err != nil {
			t.Fatal(err)
		}
		j.Close()
		s, err := OpenStopped(path, key)
		if err == nil {
			recipient, _ := transferKeys(t, "test-only")
			_, err = s.Seal(t.Context(), io.Discard, recipient)
			s.Close()
		}
		if err == nil {
			t.Fatal("unsupported or lossy source accepted", statement)
		}
	}
}
