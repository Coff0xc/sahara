package app

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func exercisePersonalSample(t *testing.T, binary string) {
	root, site := testLocalSite(t)
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	runner := localSupervisor{root: root, executable: binary}
	out := &startedSiteWriter{ready: make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- runner.run(ctx, out) }()
	select {
	case <-out.ready:
	case err := <-done:
		t.Fatal("managed group failed", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	defer func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(40 * time.Second):
			t.Error("managed group stop timeout")
		}
	}()
	if err := runPersonal(ctx, []string{"--site", root, "--sample", "--status"}, io.Discard, io.Discard); err == nil {
		t.Fatal("ambiguous mode accepted")
	}
	// A concurrent ordinary status request must never be credited to the
	// walkthrough. No management credential is sent to the public listener.
	if code, err := selfTestBusiness(ctx, root, site); code != http.StatusOK || err != nil {
		t.Fatal("independent sample", err)
	}
	var ids []string
	for range 2 {
		cmd := exec.CommandContext(ctx, binary, "local", "--site", root, "--sample")
		configureSiteCommand(cmd)
		output, err := cmd.Output()
		if err != nil || bytes.Contains(output, []byte("TRAP_")) || bytes.Contains(output, []byte(root)) ||
			!bytes.Contains(output, []byte("精确事件 ID")) {
			t.Fatal("sample not confirmed", err)
		}
		for _, field := range strings.Fields(string(output)) {
			if id, err := uuid.Parse(field); err == nil && id.String() == field {
				ids = append(ids, field)
			}
		}
	}
	if len(ids) != 2 || ids[0] == ids[1] {
		t.Fatal("missing or repeated event reference")
	}
	db, err := openVerificationDatabase(filepath.Join(root, "control", "control.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var count int
	if db.QueryRowContext(ctx, "SELECT COUNT(DISTINCT session_id) FROM events").Scan(&count) != nil || count != 3 {
		t.Fatal("expected three distinct observation groups")
	}
	var prev int64
	for _, id := range ids {
		var seq int64
		err = db.QueryRowContext(ctx, `SELECT o.sequence FROM siem_offsets o JOIN events e ON e.id=o.source_id WHERE o.kind='interaction' AND e.id=?`, id).Scan(&seq)
		if err != nil || seq <= prev || seq < 2 {
			t.Fatal("did not identify the correct synthetic event", err)
		}
		prev = seq
	}
}
