package siemexport

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/siem"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	"github.com/google/uuid"
)

func wazuhFixture(t *testing.T, n int) (WazuhConfig, siem.Page) {
	t.Helper()
	root := t.TempDir()
	c := WazuhConfig{Directory: filepath.Join(root, "ecs"), State: filepath.Join(root, "control"), Output: filepath.Join(root, "output"), MaxBytes: 1 << 20, RotateBytes: 4096, MinFreeBytes: 1 << 20, MaxFiles: 30}
	if err := privatefile.Mkdir(c.State); err != nil {
		t.Fatal(err)
	}
	p := syntheticPage()
	session := uuid.NewString()
	p.Events = nil
	for i := range n {
		p.Events = append(p.Events, siem.FromRecord(siem.Record{ID: uuid.NewString(), Session: session, Protocol: "http", Action: "root", Created: 1760000000, Sequence: int64(i + 1)}, nil, nil))
	}
	p.NextCursor, p.HighWatermark = int64(n), int64(n)
	addWazuhPage(t, c, 0, 0, p)
	return c, p
}

func addWazuhPage(t *testing.T, c WazuhConfig, prev, after int64, p siem.Page) {
	t.Helper()
	l, err := openLedger(t.Context(), c.Directory, digest([]byte("fixture")), "ecs", false)
	if err != nil {
		t.Fatal(err)
	}
	defer l.db.Close()
	if err = l.stage(t.Context(), prev, after, p, "ecs", 1<<25); err != nil {
		t.Fatal(err)
	}
	if err = l.publish(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestWazuhRotationRecoveryAndDeidentification(t *testing.T) {
	c, p := wazuhFixture(t, 64)
	r, err := Wazuh(t.Context(), c, false)
	if err != nil || r.State != "current" || r.Events != 64 || r.Remaining != 0 || r.Files < 2 || r.LastPage != 1 || r.LastPosition != 64 {
		t.Fatal(r, err)
	}
	if next, err := Wazuh(t.Context(), c, true); err != nil || next.Events != 64 || next.Files != r.Files || next.Pending {
		t.Fatal(next, err)
	}
	keys := map[string]bool{}
	var sessionRef string
	for i := 1; i <= r.Files; i++ {
		path := filepath.Join(c.Output, wazuhFile{Index: i}.name())
		raw, err := readPrivate(path, c.RotateBytes)
		if err != nil || !bytes.HasSuffix(raw, []byte("\n")) || bytes.Contains(raw, []byte(p.StreamID)) || bytes.Contains(raw, []byte(p.Events[0].Sahara.SessionID)) {
			t.Fatal("unsafe file", i, err)
		}
		for _, line := range bytes.Split(bytes.TrimSuffix(raw, []byte("\n")), []byte("\n")) {
			var doc struct {
				Integration string
				Sahara      struct {
					Event    string `json:"event_ref"`
					Session  string `json:"session_ref"`
					Protocol string
				}
			}
			if json.Unmarshal(line, &doc) != nil || doc.Integration != "sahara" || doc.Sahara.Protocol != "http" || !digestPattern.MatchString(doc.Sahara.Event) || !digestPattern.MatchString(doc.Sahara.Session) || keys[doc.Sahara.Event] {
				t.Fatal("bad or duplicate line")
			}
			if sessionRef != "" && sessionRef != doc.Sahara.Session {
				t.Fatal("session correlation changed")
			}
			sessionRef = doc.Sahara.Session
			keys[doc.Sahara.Event] = true
		}
	}
	if len(keys) != 64 {
		t.Fatal(len(keys))
	}
	c.RotateBytes = 1 << 20
	if next, err := Wazuh(t.Context(), c, false); err != nil || next.Events != 64 || next.Files != r.Files {
		t.Fatal("republished", next, err)
	}
	// Renewed source, an explicitly accepted gap and one replayed event.
	second := syntheticPage()
	second.Events = append([]siem.Event{p.Events[0]}, second.Events...)
	second.Events[1].Event.Sequence = 3
	second.Missing, second.NextCursor, second.HighWatermark = 1, 3, 3
	addWazuhPage(t, c, 1, 0, second)
	if next, err := Wazuh(t.Context(), c, true); err != nil || next.State != "behind" || next.Remaining != 1 || next.SourceMissing != 1 || next.SourceDuplicates != 1 || next.SourceStreamChanges != 1 {
		t.Fatal(next, err)
	}
	if next, err := Wazuh(t.Context(), c, false); err != nil || next.Events != 65 || next.Files != r.Files+1 || next.LastPage != 2 || next.LastPosition != 1 {
		t.Fatal(next, err)
	}
}

func TestWazuhStorageRefusalAndResume(t *testing.T) {
	c, _ := wazuhFixture(t, 32)
	c.MinFreeBytes = 1 << 50
	if r, err := Wazuh(t.Context(), c, false); !errors.Is(err, errWazuhDisk) || r.State != "capacity_refused" || r.Events != 0 {
		t.Fatal(r, err)
	}
	if _, err := os.Stat(filepath.Join(c.Output, wazuhDB)); !os.IsNotExist(err) {
		t.Fatal("initialized before free space check")
	}
	c.MinFreeBytes = 1 << 20
	for _, byFiles := range []bool{true, false} {
		c.MaxFiles, c.MaxBytes = 1, 1<<20
		if !byFiles {
			c.MaxFiles, c.MaxBytes = 30, 4096
		}
		r, err := Wazuh(t.Context(), c, false)
		if !errors.Is(err, errWazuhDisk) || r.Files != 1 || r.Pending || r.Remaining <= 0 {
			t.Fatal(r, err)
		}
		s, err := Wazuh(t.Context(), c, true)
		if err != nil || s.Files != 1 || s.Events != r.Events || s.State != "behind" {
			t.Fatal(s, err)
		}
	}
	c.MaxBytes = 1 << 20
	if r, err := Wazuh(t.Context(), c, false); err != nil || r.Events != 32 || r.Remaining != 0 {
		t.Fatal(r, err)
	}
}

func TestWazuhReopenIntent(t *testing.T) {
	for _, stage := range []string{"before", "partial", "linked", "conflict"} {
		t.Run(stage, func(t *testing.T) {
			c, _ := wazuhFixture(t, 3)
			if r, err := Wazuh(t.Context(), c, false); err != nil || r.Files != 1 {
				t.Fatal(r, err)
			}
			path := filepath.Join(c.Output, wazuhFile{Index: 1}.name())
			data, err := readPrivate(path, c.RotateBytes)
			if err != nil {
				t.Fatal(err)
			}
			dsn, err := sqliteutil.DSN(filepath.Join(c.Output, wazuhDB), url.Values{"mode": {"rw"}})
			if err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite", dsn)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec("UPDATE files SET pending=1"); err != nil {
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			if stage != "linked" {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				switch stage {
				case "partial":
					if err := privatefile.WriteExclusive(filepath.Join(c.Output, ".stage-"+digest(data)), data[:17]); err != nil {
						t.Fatal(err)
					}
				case "conflict":
					if err := privatefile.WriteExclusive(path, []byte("foreign")); err != nil {
						t.Fatal(err)
					}
				}
			}
			r, err := Wazuh(t.Context(), c, true)
			if stage == "conflict" {
				if err == nil {
					t.Fatal("status accepted a conflicting file")
				}
				if _, err := Wazuh(t.Context(), c, false); err == nil {
					t.Fatal("overwrote foreign file")
				}
				if b, _ := os.ReadFile(path); string(b) != "foreign" {
					t.Fatal("foreign file changed")
				}
				return
			}
			if err != nil || r.State != "pending" || !r.Pending || r.Files != 0 || r.Remaining != 3 {
				t.Fatal(r, err)
			}
			if stage != "linked" {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatal("status published pending data")
				}
			}
			r, err = Wazuh(t.Context(), c, false)
			if err != nil || r.Files != 1 || r.Events != 3 || r.Pending {
				t.Fatal(r, err)
			}
			if got, err := readPrivate(path, c.RotateBytes); err != nil || !bytes.Equal(data, got) {
				t.Fatal("reconstructed bytes changed", err)
			}
		})
	}
}

func TestWazuhConcurrentAndMixedData(t *testing.T) {
	c, _ := wazuhFixture(t, 28)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() { _, _ = Wazuh(t.Context(), c, false) })
	}
	wg.Wait()
	if r, err := Wazuh(t.Context(), c, false); err != nil || r.Events != 28 || r.Remaining != 0 {
		t.Fatal(r, err)
	}
	other, _ := wazuhFixture(t, 28)
	other.Output = c.Output
	if _, err := Wazuh(t.Context(), other, false); err == nil {
		t.Fatal("mixed source")
	}
	other = c
	for _, bad := range []string{c.State, filepath.Join(c.Directory, "wazuh"), filepath.Join(c.State, "wazuh")} {
		other.Output = bad
		if _, err := Wazuh(t.Context(), other, false); err == nil {
			t.Fatal("mixed directories")
		}
	}
	foreign := filepath.Join(c.Output, "foreign.jsonl")
	if err := privatefile.WriteExclusive(foreign, []byte(strings.Repeat("x", 128))); err != nil {
		t.Fatal(err)
	}
	if _, err := Wazuh(t.Context(), c, true); err == nil {
		t.Fatal("accepted unknown file")
	}
	if err := os.Remove(foreign); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(c.Output, wazuhFile{Index: 1}.name())); err != nil {
		t.Fatal(err)
	}
	if _, err := Wazuh(t.Context(), c, false); err == nil {
		t.Fatal("republished deleted file without review")
	}
}

func TestWazuhOperatorHandover(t *testing.T) {
	first, p := wazuhFixture(t, 48)
	first.MaxFiles = 1
	r, err := Wazuh(t.Context(), first, false)
	if !errors.Is(err, errWazuhDisk) || r.Files != 1 || r.Remaining == 0 {
		t.Fatal(r, err)
	}
	old, err := readPrivate(filepath.Join(first.Output, wazuhFile{Index: 1}.name()), first.RotateBytes)
	if err != nil {
		t.Fatal(err)
	}
	next := first
	next.Output, next.Previous = filepath.Join(filepath.Dir(first.Output), "rotation"), first.Output
	next.MaxFiles = 50
	for range 2 {
		fresh, err := Wazuh(t.Context(), next, false)
		if err != nil || fresh.Events != r.Remaining || fresh.PriorEvents != r.Events || fresh.Remaining != 0 || fresh.LastPosition != 48 {
			t.Fatal(fresh, err)
		}
	}
	next.Previous = ""
	fresh, err := Wazuh(t.Context(), next, true)
	if err != nil || fresh.PriorEvents != r.Events || fresh.Events != r.Remaining || fresh.State != "current" {
		t.Fatal(fresh, err)
	}
	all := append([]byte{}, old...)
	for i := 1; i <= fresh.Files; i++ {
		b, err := readPrivate(filepath.Join(next.Output, wazuhFile{Index: i}.name()), next.RotateBytes)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, b...)
	}
	set := map[string]bool{}
	var session string
	for _, raw := range bytes.Split(bytes.TrimSuffix(all, []byte("\n")), []byte("\n")) {
		var doc struct {
			Sahara struct {
				Event   string `json:"event_ref"`
				Session string `json:"session_ref"`
			}
		}
		if json.Unmarshal(raw, &doc) != nil || !digestPattern.MatchString(doc.Sahara.Session) || session != "" && session != doc.Sahara.Session || set[doc.Sahara.Event] {
			t.Fatal("rotation broke stable references or duplicated a line")
		}
		session = doc.Sahara.Session
		set[doc.Sahara.Event] = true
	}
	if len(set) != 48 {
		t.Fatal(len(set))
	}
	if b, _ := readPrivate(filepath.Join(first.Output, wazuhFile{Index: 1}.name()), first.RotateBytes); !bytes.Equal(b, old) {
		t.Fatal("changed previous segment")
	}
	bad, _ := wazuhFixture(t, 1)
	bad.Previous = first.Output
	if _, err := Wazuh(t.Context(), bad, false); err == nil {
		t.Fatal("accepted another site's cursor")
	}
	if _, err := os.Stat(bad.Output); !os.IsNotExist(err) {
		t.Fatal("created output before validating previous binding")
	}
	newest := next
	newest.Output, newest.Previous = filepath.Join(filepath.Dir(first.Output), "third"), next.Output
	last := syntheticPage()
	last.StreamID = p.StreamID
	last.Events[0].Event.Sequence = 49
	last.NextCursor, last.HighWatermark = 49, 49
	addWazuhPage(t, newest, 1, 48, last)
	if v, err := Wazuh(t.Context(), newest, false); err != nil || v.Events != 1 || v.PriorEvents != 48 || v.LastPage != 2 || v.LastPosition != 1 {
		t.Fatal(v, err)
	}
	newest.Previous = first.Output
	if _, err := Wazuh(t.Context(), newest, false); err == nil {
		t.Fatal("silent rewind of existing directory")
	}
}
