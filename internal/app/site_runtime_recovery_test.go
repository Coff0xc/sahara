package app

import (
	"bytes"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/delivery"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/google/uuid"
)

func TestSiteRuntimeRecoveryRehearsal(t *testing.T) {
	for _, mode := range []string{"queue", "corrupt-frame", "truncated", "wrong-node", "none", "journal"} {
		t.Run(mode, func(t *testing.T) {
			root, site := testLocalSite(t)
			cfg, err := site.roleConfig(root, "sensor")
			if err != nil {
				t.Fatal(err)
			}
			fixture := filepath.Join(siteSnapshotFolder(t), "queue.db")
			q, err := delivery.OpenOutbox(t.Context(), fixture, cfg.SpoolLimit)
			if err != nil {
				t.Fatal(err)
			}
			sensor := cfg.SensorID
			if mode == "wrong-node" {
				sensor = "other-http"
			}
			observation := model.Observation{EventID: uuid.New(), SensorID: sensor, SessionKey: strings.Repeat("c", 64), PeerRef: strings.Repeat("d", 24), Transport: "http", Target: "config", Method: "GET", Signals: []model.Signal{}}
			if err := q.Put(t.Context(), observation); err != nil {
				t.Fatal(err)
			}
			main, err := os.ReadFile(fixture)
			if err != nil {
				t.Fatal(err)
			}
			wal, err := os.ReadFile(fixture + "-wal")
			if errors.Join(err, q.Close()) != nil || len(wal) < 32 {
				t.Fatal("test WAL missing")
			}
			target := filepath.Join(cfg.StateDir, "outbox.db")
			if mode != "none" {
				if mode == "truncated" {
					wal = wal[:len(wal)-1]
				}
				if mode == "corrupt-frame" {
					wal[len(wal)-1] ^= 1
				}
				if err := privatefile.WriteExclusive(target, main); err != nil {
					t.Fatal(err)
				}
				if err := privatefile.WriteExclusive(target+"-wal", wal); err != nil {
					t.Fatal(err)
				}
				if mode == "journal" {
					if err := privatefile.WriteExclusive(target+"-journal", []byte("incomplete")); err != nil {
						t.Fatal(err)
					}
				}
			}
			before := storageFiles(t, root)
			var out bytes.Buffer
			err = Run(t.Context(), []string{"site-recover", "--site", root}, &out, io.Discard)
			if mode != "queue" {
				if err == nil || out.Len() != 0 || !maps.Equal(before, storageFiles(t, root)) {
					t.Fatal("failed rehearsal changed the source or claimed success", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			db, err := snapshotDatabase(target)
			if err != nil {
				t.Fatal(err)
			}
			var count int
			err = db.QueryRow("SELECT COUNT(*) FROM outbox WHERE id=?", observation.EventID.String()).Scan(&count)
			if errors.Join(err, db.Close()) != nil || count != 1 || !cleanLocalDatabase(target) {
				t.Fatal("pending queue record missing after recovery")
			}
		})
	}
}
