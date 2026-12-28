package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type restartWriter struct {
	runner  *localSupervisor
	ready   chan []*localChild
	waiting chan struct{}
	allow   chan struct{}
	ctx     context.Context
}

func (w *restartWriter) Write(b []byte) (int, error) {
	switch {
	case bytes.Contains(b, []byte("Ctrl+C")):
		select {
		case w.ready <- append([]*localChild{}, w.runner.children...):
		case <-w.ctx.Done():
		}
	case bytes.Contains(b, []byte("离线核验")):
		select {
		case w.waiting <- struct{}{}:
		case <-w.ctx.Done():
		}
		select {
		case <-w.allow:
		case <-w.ctx.Done():
		}
	}
	return len(b), nil
}

func TestSiteRestartRefusesInvalidOptionsAndState(t *testing.T) {
	root, site := testLocalSite(t)
	before := storageFiles(t, root)
	for _, args := range [][]string{
		{"--restart-limit", "-1"}, {"--restart-limit", "6"}, {"--restart-limit", "0", "--recover-wal"},
		{"--restart-limit", "1", "--restart-limit", "2"}, {"--recover-wal"}, {"--restart-limit", "1", "--recover-wal=false"},
	} {
		if err := runStartSite(t.Context(), append([]string{"--site", root}, args...), io.Discard, io.Discard); err == nil {
			t.Fatal("accepted invalid options")
		}
	}
	l, err := net.Listen("tcp4", site.address("sensor"))
	if err != nil {
		t.Fatal(err)
	}
	if err := runStartSite(t.Context(), []string{"--site", root, "--restart-limit", "2"}, io.Discard, io.Discard); err == nil {
		t.Fatal("pre-existing listener accepted")
	}
	l.Close()
	if !maps.Equal(before, storageFiles(t, root)) {
		t.Fatal("invalid startup touched local state")
	}
	runtimeTLSFixture(t, root)
	if err := os.WriteFile(filepath.Join(root, "sensor", "cert.pem"), []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	before = storageFiles(t, root)
	if err := runStartSite(t.Context(), []string{"--site", root, "--restart-limit", "1", "--recover-wal"}, io.Discard, io.Discard); err == nil {
		t.Fatal("invalid TLS accepted")
	}
	if !maps.Equal(before, storageFiles(t, root)) {
		t.Fatal("invalid TLS touched local state")
	}
}

func TestSiteRestartJournalAndSnapshot(t *testing.T) {
	root, site := testLocalSite(t)
	cfg, err := site.roleConfig(root, "control")
	if err != nil {
		t.Fatal(err)
	}
	policy := &restartPolicy{limit: 1, key: cfg.AuditKey, runID: rand.Text()}
	for range restartHistorySize + 2 {
		if err := policy.record(root, "starting"); err != nil {
			t.Fatal(err)
		}
	}
	status := runtimeStatusTest(t, root, false)
	if len(status.RestartHistory) != restartHistorySize || status.RestartHistory[0].Sequence != 3 || status.RestartError {
		t.Fatal("history was not verified or bounded")
	}
	m, err := inventorySite(t.Context(), root)
	if err != nil || validateSnapshotSite(t.Context(), root, m) != nil {
		t.Fatal("snapshot incompatible", err)
	}
	path := filepath.Join(root, "control", restartFile)
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	body = bytes.Replace(body, []byte("starting"), []byte("altered"), 1)
	if err := os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
	status = runtimeStatusTest(t, root, false)
	if len(status.RestartHistory) != 0 || !status.RestartError {
		t.Fatal("unverified history shown")
	}
	before := storageFiles(t, root)
	if !errors.Is(policy.record(root, "starting"), errRestartJournal) {
		t.Fatal("untrusted journal overwritten")
	}
	if err := runStartSite(t.Context(), []string{"--site", root, "--restart-limit", "2"}, io.Discard, io.Discard); !errors.Is(err, errRestartJournal) {
		t.Fatal("invalid history accepted", err)
	}
	if !maps.Equal(before, storageFiles(t, root)) {
		t.Fatal("failed verification wrote data")
	}
}

func exerciseLimitedRestart(t *testing.T, binary string) {
	for _, mode := range []string{"limit", "cancel", "occupied", "profile", "control-replay", "wal-blocked", "wal-damaged"} {
		t.Run(mode, func(t *testing.T) {
			root, site := testLocalSite(t)
			if mode == "control-replay" {
				runtimeTLSFixture(t, root)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 55*time.Second)
			defer cancel()
			supervisor := localSupervisor{root: root, executable: binary, restart: &restartPolicy{limit: 1, wal: mode != "wal-blocked"}}
			out := &restartWriter{runner: &supervisor, ready: make(chan []*localChild), waiting: make(chan struct{}), allow: make(chan struct{}), ctx: ctx}
			done := make(chan error, 1)
			go func() { done <- supervisor.run(ctx, out) }()
			ready := func() []*localChild {
				t.Helper()
				select {
				case next := <-out.ready:
					return next
				case err := <-done:
					t.Fatal("supervisor exited before successful launch", err)
				case <-ctx.Done():
					t.Fatal("startup timeout")
				}
				return nil
			}
			stopChild := func(children []*localChild, role string) {
				t.Helper()
				for _, c := range children {
					if c.role == role {
						if err := c.cmd.Process.Kill(); err != nil {
							t.Fatal(err)
						}
						return
					}
				}
				t.Fatal("missing managed role")
			}
			current := ready()
			role := "sensor"
			if mode == "control-replay" || mode == "wal-blocked" || mode == "wal-damaged" {
				role = "control"
				c := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
				response, err := c.Get("http://" + site.address("sensor") + "/")
				if err != nil {
					t.Fatal(err)
				}
				response.Body.Close()
				if response.StatusCode >= 500 {
					t.Fatal("local sample was not stored")
				}
			}
			stopChild(current, role)
			select {
			case <-out.waiting:
			case err := <-done:
				t.Fatal("no managed backoff", err)
			case <-ctx.Done():
				t.Fatal("backoff timeout")
			}
			for _, child := range current {
				select {
				case <-child.done:
				default:
					t.Fatal("previous generation still running")
				}
			}
			if release, err := lockSupervisor(root, false); err == nil {
				release()
				t.Fatal("group lock released during backoff")
			}
			if release, err := holdStandaloneServeAccess(filepath.Join(root, "sensor")); err == nil {
				release()
				t.Fatal("unexpected standalone role accepted")
			}
			if err := runStartSite(ctx, []string{"--site", root}, io.Discard, io.Discard); !errors.Is(err, errSiteBusy) {
				t.Fatal("concurrent launch", err)
			}
			var competitor net.Listener
			walPath := filepath.Join(root, "control", "control.db-wal")
			var broken []byte
			switch mode {
			case "wal-damaged":
				body, err := os.ReadFile(walPath)
				if err != nil || len(body) < 33 {
					t.Fatal("missing synthetic WAL")
				}
				broken = body[:len(body)-1]
				if err := os.WriteFile(walPath, broken, 0600); err != nil {
					t.Fatal(err)
				}
			case "occupied":
				l, err := net.Listen("tcp4", site.address("sensor"))
				if err != nil {
					t.Fatal(err)
				}
				competitor = l
				defer l.Close()
			case "profile":
				file := filepath.Join(root, "sensor", ".env")
				f, err := os.OpenFile(file, os.O_WRONLY|os.O_APPEND, 0600)
				if err != nil {
					t.Fatal(err)
				}
				_, err = f.WriteString("\n# manual edit\n")
				if errors.Join(err, f.Close()) != nil {
					t.Fatal(err)
				}
			case "cancel":
				cancel()
			}
			close(out.allow)
			last, success := "cancelled", false
			switch mode {
			case "limit", "control-replay":
				fresh := ready()
				if len(fresh) != 3 {
					t.Fatal("incomplete relaunch")
				}
				for i, child := range fresh {
					if child == current[i] {
						t.Fatal("previous group reused")
					}
				}
				runtimeStatusTest(t, root, true)
				if mode == "limit" {
					last = "limit_reached"
					stopChild(fresh, "terminal")
				} else {
					cancel()
					success = true
				}
			case "occupied":
				last = "port_busy"
			case "profile":
				last = "profile_changed"
			case "wal-blocked":
				last = "wal_blocked"
			case "wal-damaged":
				last = "wal_failed"
			case "cancel":
				success = true
			}
			select {
			case err := <-done:
				if (err == nil) != success {
					t.Fatal("unexpected supervisor result", err)
				}
				if mode == "limit" && !errors.Is(err, errRestartLimit) {
					t.Fatal("missing limit reason", err)
				}
			case <-time.After(35 * time.Second):
				t.Fatal("shutdown timeout")
			}
			if competitor != nil {
				if err := competitor.Close(); err != nil {
					t.Fatal("unmanaged listener was closed", err)
				}
			}
			waitSiteStopped(t, root, site)
			if broken != nil {
				body, err := os.ReadFile(walPath)
				if err != nil || !bytes.Equal(body, broken) {
					t.Fatal("failed rehearsal changed original WAL")
				}
			}
			history := runtimeStatusTest(t, root, false).RestartHistory
			if len(history) < 3 || history[len(history)-1].State != last {
				t.Fatalf("unexpected restart history %+v", history)
			}
			if mode == "control-replay" {
				raw, _ := json.Marshal(history)
				if !bytes.Contains(raw, []byte("wal_verified")) {
					t.Fatal("no verified WAL recovery")
				}
				db, err := snapshotDatabase(filepath.Join(root, "control", "control.db"))
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				var n int
				if db.QueryRow("SELECT COUNT(*) FROM events").Scan(&n) != nil || n < 1 {
					t.Fatal("committed event lost after automatic replay")
				}
			}
		})
	}
}
