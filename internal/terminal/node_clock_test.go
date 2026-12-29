package terminal

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

func TestNodeClockWallTimeAndUptime(t *testing.T) {
	shell := fixtureShell(t)
	ctx := t.Context()
	date := shell.Execute(ctx, "date -u")
	since := shell.Execute(ctx, "uptime -s")
	pretty := shell.Execute(ctx, "uptime")
	if date.Status != 0 || since.Status != 0 || pretty.Status != 0 {
		t.Fatalf("clock reads failed: %+v %+v %+v", date, since, pretty)
	}
	now, err := time.Parse(time.UnixDate, strings.TrimSpace(date.Stdout))
	if err != nil {
		t.Fatal(err)
	}
	boot, err := time.ParseInLocation(time.DateTime, strings.TrimSpace(since.Stdout), time.Local)
	if err != nil {
		t.Fatal(err)
	}
	var clock string
	var days, hours, minutes int
	if _, err := fmt.Sscanf(strings.TrimSpace(pretty.Stdout), "%s up %d days, %d:%d", &clock, &days, &hours, &minutes); err != nil {
		t.Fatal(err)
	}
	implied := boot.Add(time.Duration(days*1440+hours*60+minutes) * time.Minute)
	if delta := now.Sub(implied).Abs(); delta >= time.Minute {
		t.Fatalf("date %s differs from boot + uptime %s by %v", now, implied, delta)
	}
}

func TestNodeClockPersistsAcrossReconnectAndServiceRestart(t *testing.T) {
	zone := time.FixedZone("LOCAL", 8*60*60)
	start := time.Date(2026, 12, 31, 23, 55, 12, 0, zone)
	now := start
	read := func() time.Time { return now }
	scene := fixtureShell(t).Persona
	connect := func(dir string) *Shell {
		t.Helper()
		clock, err := loadNodeClock(dir, read)
		if err != nil {
			t.Fatal(err)
		}
		return NewShell(scene, newTreeWithClock(scene, clock), "deploy", nil)
	}
	check := func(s *Shell, cmd, want string) {
		t.Helper()
		if r := s.Execute(t.Context(), cmd); r.Status != 0 || r.Stdout != want+"\n" {
			t.Fatalf("%q = %+v, want %q", cmd, r, want)
		}
	}
	dir := t.TempDir()
	first := connect(dir)
	check(first, "uptime -p", "up 0 minutes")
	check(first, "uptime -s", "2026-12-31 23:55:12")
	now = start.Add(135 * time.Minute)
	for _, s := range []*Shell{first, connect(dir)} {
		check(s, "uptime -s", "2026-12-31 23:55:12")
		check(s, "uptime -p", "up 2 hours, 15 minutes")
		check(s, "date '+%F %T'", "2027-01-01 02:10:12")
	}
	// Simulate a stopped node receiving a new boot record in the same
	// state directory. Old observations retain their original time base.
	record := filepath.Join(dir, NodeBootFile)
	if err := os.WriteFile(record, []byte(now.UTC().Format(time.RFC3339)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	reboot := connect(dir)
	check(reboot, "uptime -p", "up 0 minutes")
	check(reboot, "uptime -s", "2027-01-01 02:10:12")
	if boot, err := ReadNodeBoot(dir); err != nil || !boot.Equal(now) || !first.Tree.bootTime().Equal(start) {
		t.Fatalf("incorrect reconstructed boot: %v, %v", boot, err)
	}
	now = start.Add(-time.Second)
	if r := first.Execute(t.Context(), "uptime"); r.Status == 0 || r.Stdout != "" {
		t.Fatalf("reported success with clock earlier than boot: %+v", r)
	}
	if _, err := loadNodeClock(dir, read); err == nil {
		t.Fatal("accepted future boot")
	}
}

func TestNodeClockRefusesInvalidRecord(t *testing.T) {
	for _, raw := range []string{"", "2026-01-01T00:00:00Z\nother", "invalid\n", "1900-01-01T00:00:00Z\n"} {
		dir := t.TempDir()
		if err := privatefile.WriteExclusive(filepath.Join(dir, NodeBootFile), []byte(raw)); err != nil {
			t.Fatal(err)
		}
		if _, err := loadNodeClock(dir, time.Now); err == nil {
			t.Fatalf("accepted malformed boot record %q", raw)
		}
	}
}
