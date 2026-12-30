package app

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/opsreport"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
)

type calendarStatus struct {
	Status, Directory, Timezone, Period, Format string
	PeriodStart                                 string    `json:"period_start"`
	WeekStart                                   string    `json:"week_start"`
	Generated                                   time.Time `json:"generated_at"`
	Start                                       time.Time `json:"start"`
	End                                         time.Time `json:"end_exclusive"`
	Files                                       int
	Reused                                      *bool
}

func calendarCLI(t *testing.T, want error, args ...string) calendarStatus {
	t.Helper()
	var out bytes.Buffer
	err := Run(t.Context(), append([]string{"report"}, args...), &out, io.Discard)
	if !errors.Is(err, want) {
		t.Fatalf("report: expected %v, got %v", want, err)
	}
	var status calendarStatus
	if want != nil {
		if out.Len() != 0 {
			t.Fatal("unexpected success payload on failure")
		}
	} else if json.Unmarshal(out.Bytes(), &status) != nil || status.Status != "verified" || status.Generated.IsZero() {
		t.Fatal("missing authenticated completion receipt")
	}
	return status
}

func TestOpsReportCalendarCLI(t *testing.T) {
	site, local := testLocalSite(t)
	cfg, err := local.roleConfig(site, "control")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "reports")
	args := []string{"--site", site, "--directory", dir, "--timezone", "Asia/Shanghai", "--period", "month", "--period-start", "2024-02-01"}
	before := storageFiles(t, site)
	first := calendarCLI(t, nil, args...)
	if first.Period != "month" || first.PeriodStart != "2024-02-01" || first.Files != 2 || first.Timezone != "Asia/Shanghai" ||
		first.End.Sub(first.Start) != 29*24*time.Hour || first.Reused == nil || *first.Reused || first.Format != "both" {
		t.Fatal("unexpected period or new report marked reused")
	}
	if !maps.Equal(before, storageFiles(t, site)) {
		t.Fatal("report changed stopped site inventory")
	}
	original := storageFiles(t, dir)
	second := calendarCLI(t, nil, args...)
	if second.Reused == nil || !*second.Reused || second.Directory != first.Directory || !second.Generated.Equal(first.Generated) ||
		!maps.Equal(original, storageFiles(t, dir)) {
		t.Fatal("restart changed published files")
	}
	verify := []string{"verify", "--site", site, "--directory", first.Directory}
	if result := calendarCLI(t, nil, verify...); result.Files != 2 || result.PeriodStart != first.PeriodStart || result.Reused != nil {
		t.Fatal("calendar verification result")
	}
	calendarCLI(t, errPeriodConflict, append(args, "--format", "json")...)
	calendarCLI(t, errReportNested, "--site", site, "--directory", first.Directory, "--timezone", "UTC", "--period", "day")
	calendarCLI(t, errReportNested, "--site", site, "--directory", filepath.Join(first.Directory, "nested"), "--days", "1")
	child := filepath.Join(first.Directory, "existing-child")
	if err := privatefile.Mkdir(child); err != nil {
		t.Fatal(err)
	}
	calendarCLI(t, errReportNested, "--site", site, "--directory", filepath.Join(child, "new"), "--days", "1")
	calendarCLI(t, errReportNested, "--site", site, "--directory", child, "--timezone", "UTC", "--period", "day")
	if err := os.Remove(child); err != nil {
		t.Fatal("nested report wrote new data", err)
	}
	if !maps.Equal(original, storageFiles(t, dir)) {
		t.Fatal("conflicting format rewrote existing publication")
	}
	calendarCLI(t, nil, verify...)
	var report opsreport.Report
	for _, name := range []string{"operations.json", "operations.html", "receipt.json"} {
		raw, err := opsFile(filepath.Join(first.Directory, name))
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{cfg.AuditKey, cfg.AdminToken, "offline-1", site, "<script", "https://"} {
			if bytes.Contains(raw, []byte(secret)) {
				t.Fatal("private data in", name)
			}
		}
		if name == "operations.json" && (json.Unmarshal(raw, &report) != nil || report.Window.Calendar == nil || report.Window.Calendar.PreviousDays != 31 ||
			report.Window.Partial || len(report.Daily) != 29 || report.Daily[28].Date != "2024-02-29") {
			t.Fatal("wrong previous month or partial report")
		}
	}
	if _, err := verifyOpsReport(first.Directory, strings.Repeat("X", 48)); err == nil {
		t.Fatal("different signing identity accepted")
	}
	if err := os.WriteFile(filepath.Join(first.Directory, "operations.html"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	broken := storageFiles(t, dir)
	calendarCLI(t, errReportOutput, verify...)
	calendarCLI(t, errPeriodConflict, args...)
	if !maps.Equal(broken, storageFiles(t, dir)) {
		t.Fatal("damaged publication overwritten")
	}
}

func TestOpsReportCalendarOptionConflicts(t *testing.T) {
	site, _ := testLocalSite(t)
	dir := filepath.Join(t.TempDir(), "reports")
	args := []string{"report", "--site", site, "--directory", dir}
	for _, flags := range [][]string{
		{"--period", "day"}, {"--period", "day", "--timezone", "Local"}, {"--period", "day", "--timezone", "UTC", "--days", "7"},
		{"--period", "month", "--timezone", "UTC", "--interval", "0s"}, {"--period", "day", "--timezone", "UTC", "--end="},
		{"--period", "day", "--timezone", "UTC", "--week-start", "monday"}, {"--period", "week", "--timezone", "UTC"},
		{"--period", "week", "--timezone", "UTC", "--week-start", "unknown"}, {"--period", "week", "--timezone", "UTC", "--week-start", "monday", "--period-start", "2024-02-01"},
		{"--period", "month", "--timezone", "UTC", "--period-start", "2024-02-02"}, {"--period", "month", "--timezone", "UTC", "--period-start", "2999-01-01"},
		{"--period", "day", "--timezone", "UTC", "--period-start="}, {"--period", "day", "--timezone", "UTC", "--period-start", "2024-03-01", "--follow"},
		{"--period", "week", "--period", "month", "--timezone", "UTC"}, {"--period", "day", "--timezone", "UTC", "--timezone", "UTC"},
		{"--period", "day", "--timezone", "UTC", "--state-dir="},
		{"--period-start", "2024-02-01"}, {"--week-start", "sunday"}, {"--follow"}, {"--period="}, {"--period", "quarter", "--timezone", "UTC"},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		err := Run(ctx, append(args, flags...), io.Discard, io.Discard)
		cancel()
		if !errors.Is(err, errPeriodOptions) && !errors.Is(err, opsreport.ErrCalendar) {
			t.Fatal(flags, err)
		}
	}
	calendarCLI(t, errPeriodOptions, "--period", "day", "--timezone", "UTC", "--directory", dir)
	calendarCLI(t, errControlOutput, "--period", "day", "--timezone", "UTC", "--site", site, "--directory", filepath.Join(site, "inside"))
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("invalid options produced reports")
	}
}

func TestOpsReportCalendarReceiptBinding(t *testing.T) {
	site, local := testLocalSite(t)
	cfg, err := local.roleConfig(site, "control")
	if err != nil {
		t.Fatal(err)
	}
	parent := siteSnapshotFolder(t)
	args := []string{"--site", site, "--directory", parent, "--period", "week", "--week-start", "monday", "--period-start", "2024-02-26", "--timezone", "Asia/Shanghai"}
	original := calendarCLI(t, nil, args...)
	path := filepath.Join(original.Directory, "receipt.json")
	raw, err := opsFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, variant := range []string{"binding", "week_start", "previous_start", "timestamp", "format", "unknown", "legacy"} {
		var receipt opsReceipt
		if json.Unmarshal(raw, &receipt) != nil || receipt.Version != 2 || receipt.Calendar == nil {
			t.Fatal("missing calendar receipt fields")
		}
		switch variant {
		case "binding":
			receipt.Calendar.Binding = strings.Repeat("2", 64)
		case "week_start":
			receipt.Calendar.WeekStart = "sunday"
		case "previous_start":
			receipt.Calendar.PreviousStart = receipt.Start
		case "timestamp":
			receipt.Start = receipt.Start.UTC()
		case "format":
			receipt.Calendar.Format = "json"
		case "legacy":
			receipt.Version = 1
		}
		// Differentiate a modified receipt from structurally inconsistent
		// instructions, even if signed with the synthetic test key.
		if variant != "binding" {
			receipt.MAC = receipt.signature(cfg.AuditKey)
		}
		altered, err := json.MarshalIndent(receipt, "", "  ")
		if variant == "unknown" {
			altered = bytes.Replace(altered, []byte("{"), []byte("{\n  \"unexpected\": 1,"), 1)
		}
		if err != nil || os.WriteFile(path, altered, 0600) != nil {
			t.Fatal("fixture write failed")
		}
		calendarCLI(t, errReportOutput, "verify", "--site", site, "--directory", original.Directory)
		calendarCLI(t, errPeriodConflict, args...)
	}
}

func TestOpsReportCalendarStandalone(t *testing.T) {
	state := siteSnapshotFolder(t)
	t.Chdir(state)
	key := strings.Repeat("a", 48)
	t.Setenv("TRAP_AUDIT_KEY", key)
	if err := privatefile.WriteExclusive(filepath.Join(state, ".env"), []byte("TRAP_AUDIT_KEY="+key+"\n")); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(state, "control.db"), key)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	dir := filepath.Join(t.TempDir(), "calendar")
	args := []string{"--state-dir", state, "--directory", dir, "--timezone", "America/New_York", "--period", "week", "--week-start", "sunday", "--period-start", "2024-03-10", "--format", "html"}
	calendarCLI(t, errPeriodSource, args...)
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		return db.Audit(ctx, tx, "ops_fixture", map[string]any{"extra": "private-fixture"})
	}); err != nil {
		t.Fatal(err)
	}
	var stream string
	if err := db.DB.QueryRow("SELECT uuid FROM siem_stream WHERE id=1").Scan(&stream); err != nil {
		t.Fatal(err)
	}
	release, err := controlProfileLease(state, true)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if release != nil {
			release()
		}
	}()
	calendarCLI(t, errReportLease, args...)
	release()
	release = nil
	for _, invalid := range []string{"AAAAAAAA-AAAA-4AAA-8AAA-AAAAAAAAAAAA", "00000000-0000-0000-0000-000000000000"} {
		if _, err := db.DB.ExecContext(ctx, "UPDATE siem_stream SET uuid=? WHERE id=1", invalid); err != nil {
			t.Fatal(err)
		}
		calendarCLI(t, errPeriodSource, args...)
	}
	if _, err := db.DB.ExecContext(ctx, "UPDATE siem_stream SET uuid=? WHERE id=1", stream); err != nil {
		t.Fatal(err)
	}
	status := calendarCLI(t, nil, args...)
	if status.WeekStart != "sunday" || status.End.Sub(status.Start) != 167*time.Hour || status.Files != 1 || status.Format != "html" {
		t.Fatal("bad weekly report")
	}
	for _, name := range []string{"receipt.json", "operations.html"} {
		raw, err := opsFile(filepath.Join(status.Directory, name))
		if err != nil || bytes.Contains(raw, []byte(stream)) || bytes.Contains(raw, []byte("private-fixture")) ||
			name == "operations.html" && !bytes.Contains(raw, []byte("周日起")) {
			t.Fatal("unexpected report data", name, err)
		}
	}
	if err := db.RenewSIEMStream(ctx); err != nil {
		t.Fatal(err)
	}
	calendarCLI(t, errPeriodConflict, args...)
	calendarCLI(t, nil, "verify", "--state-dir", state, "--directory", status.Directory)
	if _, err := db.DB.ExecContext(ctx, "UPDATE audit SET hash='invalid' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	calendarCLI(t, errReportRead, args...)
}

func TestOpsReportCalendarConcurrent(t *testing.T) {
	ctx := t.Context()
	site, local := testLocalSite(t)
	cfg, err := local.roleConfig(site, "control")
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.OpenWriter(ctx, filepath.Join(cfg.StateDir, "control.db"), cfg.AuditKey, filepath.Join(t.TempDir(), "mirror.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	commit := func() string {
		var id string
		if err := db.DB.QueryRowContext(ctx, "SELECT commit_id FROM recovery_pair WHERE id=1").Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	before := commit()
	parent := siteSnapshotFolder(t)
	args := []string{"report", "--site", site, "--directory", parent, "--period", "month", "--period-start", "2024-01-01", "--timezone", "UTC", "--format", "json"}
	const workers = 4
	var wg sync.WaitGroup
	ready := make(chan struct{})
	var results [workers]calendarStatus
	var failures [workers]error
	for i := range workers {
		wg.Go(func() {
			<-ready
			var out bytes.Buffer
			if err := Run(ctx, args, &out, io.Discard); err != nil {
				failures[i] = err
				return
			}
			failures[i] = json.Unmarshal(out.Bytes(), &results[i])
		})
	}
	close(ready)
	wg.Wait()
	published := 0
	for i, status := range results {
		if failures[i] != nil || status.Reused == nil || status.Status != "verified" || status.Files != 1 ||
			status.Directory != results[0].Directory || status.Generated != results[0].Generated {
			t.Fatalf("concurrent publisher %d: %v", i, failures[i])
		}
		if !*status.Reused {
			published++
		}
	}
	entries, err := os.ReadDir(parent)
	if err != nil || len(entries) != 1 || published != 1 || !db.ReplicaReady() || before != commit() {
		t.Fatalf("publication count %d, entries %d, error %v", published, len(entries), err)
	}
	saved := storageFiles(t, parent)
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		return db.Audit(ctx, tx, "post_publication_fixture", map[string]any{})
	}); err != nil {
		t.Fatal(err)
	}
	if retry := calendarCLI(t, nil, args[1:]...); retry.Reused == nil || !*retry.Reused ||
		before == commit() || !maps.Equal(saved, storageFiles(t, parent)) {
		t.Fatal("late activity changed a completed report")
	}
}

type brokenReportOutput struct{}

func (brokenReportOutput) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestOpsReportCalendarInterruptedPublication(t *testing.T) {
	site, local := testLocalSite(t)
	cfg, err := local.roleConfig(site, "control")
	if err != nil {
		t.Fatal(err)
	}
	parent := siteSnapshotFolder(t)
	args := []string{"--site", site, "--directory", parent, "--timezone", "UTC", "--period", "day", "--period-start", "2024-05-01"}
	now := time.Now()
	w, err := opsreport.NewCalendarWindow("UTC", "day", "", "2024-05-01", now)
	if err != nil {
		t.Fatal(err)
	}
	c := opsOptions{site: site, format: "both"}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	seal := &periodReceipt{Period: "day", StartDate: "2024-05-01", PreviousStart: w.PreviousStart, Format: "both", Binding: strings.Repeat("a", 64)}
	dir := filepath.Join(parent, periodName(w))
	if ok, err := c.publishCalendar(ctx, cfg, opsreport.Report{Generated: now, Window: w}, dir, seal); ok || !errors.Is(err, context.Canceled) {
		t.Fatal("published a canceled report", err)
	}
	if files, err := os.ReadDir(parent); err != nil || len(files) != 0 {
		t.Fatal("left staged files on cancellation")
	}
	// Commit completed but stdout was disconnected. The next attempt
	// must authenticate that result without generating a second report.
	if err := Run(t.Context(), append([]string{"report"}, args...), brokenReportOutput{}, io.Discard); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal("missing handoff error", err)
	}
	saved := storageFiles(t, parent)
	retry := calendarCLI(t, nil, args...)
	if retry.Reused == nil || !*retry.Reused || !maps.Equal(saved, storageFiles(t, parent)) {
		t.Fatal("retry changed a published report")
	}
	if err := privatefile.WriteExclusive(filepath.Join(dir, "extra.txt"), []byte("not-in-receipt")); err != nil {
		t.Fatal(err)
	}
	calendarCLI(t, errReportOutput, "verify", "--site", site, "--directory", dir)
	calendarCLI(t, errPeriodConflict, args...)
	other := filepath.Join(parent, "operations-day-2024-05-02-UTC")
	if err := privatefile.Mkdir(other); err != nil {
		t.Fatal(err)
	}
	args[len(args)-1] = "2024-05-02"
	calendarCLI(t, errPeriodConflict, args...)
	if files, err := os.ReadDir(other); err != nil || len(files) != 0 {
		t.Fatal("replaced an existing directory")
	}
}

func TestOpsReportCalendarFollow(t *testing.T) {
	ctx := t.Context()
	site, _ := testLocalSite(t)
	parent := siteSnapshotFolder(t)
	c := opsOptions{opsPeriod: opsPeriod{period: "day", follow: true}, site: site, dir: parent, zone: "America/New_York", format: "json"}
	// March 8, 2026 is a 23-hour day in this timezone. Fake one second
	// of work during generation; the next check still falls on the minute.
	now := time.Date(2026, time.March, 9, 3, 59, 58, 0, time.UTC)
	reads, waits := 0, 0
	clock := periodClock{
		now: func() time.Time {
			reads++
			if reads == 2 {
				now = now.Add(time.Second)
			}
			return now
		},
		wait: func(_ context.Context, d time.Duration) error {
			if unlock, err := lockSiteManifest(site, true); err != nil {
				t.Fatal("sleeping with maintenance lock", err)
			} else {
				unlock()
			}
			if (waits == 0 && d != time.Second) || (waits > 0 && d != time.Minute) {
				t.Fatal("foreground drift", waits, d)
			}
			waits++
			if waits == 3 {
				return context.Canceled
			}
			now = now.Add(d)
			return nil
		},
	}
	var out bytes.Buffer
	if err := c.runCalendar(ctx, &out, clock); err != nil {
		t.Fatal(err)
	}
	var first, second calendarStatus
	decode := json.NewDecoder(&out)
	if decode.Decode(&first) != nil || decode.Decode(&second) != nil || !errors.Is(decode.Decode(&calendarStatus{}), io.EOF) ||
		first.PeriodStart != "2026-03-07" || second.PeriodStart != "2026-03-08" || !first.End.Equal(second.Start) ||
		second.End.Sub(second.Start) != 23*time.Hour || !second.End.Equal(second.Generated) || waits != 3 {
		t.Fatal("expected exactly two contiguous local day reports")
	}
	// A restart during the same local day only verifies the winner.
	saved := storageFiles(t, parent)
	clock.wait = func(context.Context, time.Duration) error { return context.Canceled }
	if err := c.runCalendar(ctx, &out, clock); err != nil {
		t.Fatal(err)
	}
	var restarted calendarStatus
	if json.Unmarshal(out.Bytes(), &restarted) != nil || restarted.Reused == nil || !*restarted.Reused ||
		restarted.Directory != second.Directory || !maps.Equal(saved, storageFiles(t, parent)) {
		t.Fatal("foreground restart rewrote a calendar day")
	}
	// Also exercise actual flag parsing and cancellation, without sleeping.
	stopCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	sink := &opsStopWriter{stop: cancel}
	if err := Run(stopCtx, []string{"report", "--site", site, "--directory", parent, "--timezone", "UTC", "--period", "week",
		"--week-start", "wednesday", "--follow"}, sink, io.Discard); err != nil {
		t.Fatal(err)
	}
	var actual calendarStatus
	if stopCtx.Err() != context.Canceled || json.Unmarshal(sink.Bytes(), &actual) != nil || actual.WeekStart != "wednesday" || actual.End.After(time.Now()) {
		t.Fatal("unexpected real foreground result or cancellation")
	}
}

func TestOpsReportCalendarFollowStops(t *testing.T) {
	for _, test := range []struct {
		name  string
		shift int
		want  error
	}{
		{"missed-period", 2, errPeriodGap},
		{"earlier-period", -1, errPeriodGap},
		{"renewed-stream", 1, errPeriodSource},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			site, local := testLocalSite(t)
			cfg, err := local.roleConfig(site, "control")
			if err != nil {
				t.Fatal(err)
			}
			c := opsOptions{opsPeriod: opsPeriod{period: "day", follow: true}, site: site, dir: siteSnapshotFolder(t), zone: "UTC", format: "html"}
			now := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
			waited := false
			clock := periodClock{
				now: func() time.Time { return now },
				wait: func(context.Context, time.Duration) error {
					if waited {
						t.Fatal("failed to stop at a discontinuity")
					}
					waited = true
					now = now.AddDate(0, 0, test.shift)
					if test.want == errPeriodSource {
						db, err := store.Open(ctx, filepath.Join(cfg.StateDir, "control.db"), cfg.AuditKey)
						if err != nil {
							t.Fatal(err)
						}
						defer db.Close()
						if err := db.RenewSIEMStream(ctx); err != nil {
							t.Fatal(err)
						}
					}
					return nil
				},
			}
			var out bytes.Buffer
			if err := c.runCalendar(ctx, &out, clock); !errors.Is(err, test.want) {
				t.Fatal(err)
			}
			var only calendarStatus
			entries, err := os.ReadDir(c.dir)
			if err != nil || len(entries) != 1 || json.Unmarshal(out.Bytes(), &only) != nil || only.PeriodStart != "2025-12-31" {
				t.Fatal("unexpected publication after discontinuity")
			}
		})
	}
}

func TestOpsReportCalendarFollowRestartRejectsPublishedGap(t *testing.T) {
	site, _ := testLocalSite(t)
	parent := siteSnapshotFolder(t)
	zone := "UTC"
	now := time.Now()
	if hour := now.UTC().Hour(); hour < 2 || hour >= 22 {
		zone = "Asia/Tokyo"
	}
	w, err := opsreport.NewCalendarWindow(zone, "day", "", "", now)
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"--site", site, "--directory", parent, "--timezone", zone, "--period", "day"}
	older := w.Start.AddDate(0, 0, -2).Format("2006-01-02")
	missing := w.Start.AddDate(0, 0, -1).Format("2006-01-02")
	calendarCLI(t, nil, append(append([]string{}, args...), "--period-start", older)...)
	saved := storageFiles(t, parent)
	follow := func(want error) *opsStopWriter {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		sink := &opsStopWriter{stop: cancel}
		actual := Run(ctx, append(append([]string{"report"}, args...), "--follow"), sink, io.Discard)
		if !errors.Is(actual, want) {
			t.Fatalf("restarted real foreground command: want %v, got %v", want, actual)
		}
		return sink
	}
	if sink := follow(errPeriodGap); sink.Len() != 0 || !maps.Equal(saved, storageFiles(t, parent)) {
		t.Fatal("a missing completed calendar period was silently skipped")
	}
	bridge := calendarCLI(t, nil, append(append([]string{}, args...), "--period-start", missing)...)
	var completed calendarStatus
	if sink := follow(nil); json.Unmarshal(sink.Bytes(), &completed) != nil || completed.Reused == nil || *completed.Reused ||
		!completed.Start.Equal(bridge.End) || !completed.Start.Equal(w.Start) {
		t.Fatal("explicit recovery did not restore the live contiguous schedule")
	}
	calendarCLI(t, nil, "verify", "--site", site, "--directory", completed.Directory)
	saved = storageFiles(t, parent)
	if sink := follow(nil); json.Unmarshal(sink.Bytes(), &completed) != nil || completed.Reused == nil || !*completed.Reused || !maps.Equal(saved, storageFiles(t, parent)) {
		t.Fatal("second foreground restart changed the already signed receipt")
	}
}

func TestOpsReportCalendarFollowRestartAcrossDSTAndStreamRenewal(t *testing.T) {
	site, local := testLocalSite(t)
	parent := siteSnapshotFolder(t)
	const zone = "America/New_York"
	args := []string{"--site", site, "--directory", parent, "--timezone", zone, "--period", "day"}
	first := calendarCLI(t, nil, append(append([]string{}, args...), "--period-start", "2024-03-09")...)
	last := calendarCLI(t, nil, append(append([]string{}, args...), "--period-start", "2024-03-11")...)
	c := opsOptions{opsPeriod: opsPeriod{period: "day", follow: true}, site: site, dir: parent, zone: zone, format: "both"}
	clock := periodClock{
		now:  func() time.Time { return time.Date(2024, time.March, 12, 12, 0, 0, 0, time.UTC) },
		wait: func(context.Context, time.Duration) error { return context.Canceled },
	}
	var output bytes.Buffer
	if err := c.runCalendar(t.Context(), &output, clock); !errors.Is(err, errPeriodGap) || output.Len() != 0 {
		t.Fatal("DST restart silently skipped the missing day", err)
	}
	bridge := calendarCLI(t, nil, append(append([]string{}, args...), "--period-start", "2024-03-10")...)
	if err := c.runCalendar(t.Context(), &output, clock); err != nil {
		t.Fatal(err)
	}
	var third calendarStatus
	if json.Unmarshal(output.Bytes(), &third) != nil || third.Reused == nil || !*third.Reused || third.Directory != last.Directory ||
		first.End.Sub(first.Start) != 24*time.Hour || bridge.End.Sub(bridge.Start) != 23*time.Hour ||
		third.End.Sub(third.Start) != 24*time.Hour || !first.End.Equal(bridge.Start) || !bridge.End.Equal(third.Start) {
		t.Fatal("recovered signed local calendar dates do not span DST correctly")
	}
	for _, report := range []calendarStatus{first, bridge, third} {
		calendarCLI(t, nil, "verify", "--site", site, "--directory", report.Directory)
		var generated opsreport.Report
		if raw, err := opsFile(filepath.Join(report.Directory, "operations.json")); err != nil || json.Unmarshal(raw, &generated) != nil ||
			generated.ObservedDays != 0 || generated.AdmissionRefusals != nil || generated.Comparison == nil ||
			generated.Comparison.DurationSeconds != int64(report.End.Sub(report.Start).Seconds()) ||
			len(generated.Comparison.NoEventDates) != 1 || generated.Comparison.NoEventDates[0] != report.PeriodStart {
			t.Fatal("a day without retained observations lost its calendar or unknown coverage semantics", err)
		}
	}
	firstReceipt := filepath.Join(first.Directory, "receipt.json")
	raw, err := opsFile(firstReceipt)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(firstReceipt, append(append([]byte{}, raw...), ' '), 0600); err != nil {
		t.Fatal(err)
	}
	output.Reset()
	if err := c.runCalendar(t.Context(), &output, clock); !errors.Is(err, errPeriodConflict) || output.Len() != 0 {
		t.Fatal("restart accepted a corrupted earlier publication", err)
	}
	if err := os.WriteFile(firstReceipt, raw, 0600); err != nil {
		t.Fatal(err)
	}
	saved := storageFiles(t, parent)
	cfg, err := local.roleConfig(site, "control")
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(t.Context(), filepath.Join(cfg.StateDir, "control.db"), cfg.AuditKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(db.RenewSIEMStream(t.Context()), db.Close()); err != nil {
		t.Fatal(err)
	}
	output.Reset()
	if err := c.runCalendar(t.Context(), &output, clock); !errors.Is(err, errPeriodSource) || output.Len() != 0 || !maps.Equal(saved, storageFiles(t, parent)) {
		t.Fatal("a restarted schedule accepted another source stream", err)
	}
}

func TestOpsReportCalendarFollowProcessInterruption(t *testing.T) {
	const childArgs = "SAHARA_OPS_REPORT_TEST_CHILD_ARGS"
	if raw := os.Getenv(childArgs); raw != "" {
		var args []string
		if err := json.Unmarshal([]byte(raw), &args); err != nil {
			t.Fatal(err)
		}
		if err := Run(t.Context(), args, os.Stdout, os.Stderr); err != nil {
			t.Fatal(err)
		}
		return
	}
	site, _ := testLocalSite(t)
	parent := siteSnapshotFolder(t)
	args, err := json.Marshal([]string{"report", "--site", site, "--directory", parent, "--timezone", "UTC", "--period", "day", "--follow"})
	if err != nil {
		t.Fatal(err)
	}
	publication := func() calendarStatus {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestOpsReportCalendarFollowProcessInterruption$")
		child.Env = append(os.Environ(), childArgs+"="+string(args))
		output, err := child.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		child.Stderr = io.Discard
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		// The child remains in its real minute-aligned follow loop. Stop only
		// the spawned test process after it publishes the signed receipt.
		line, readErr := bufio.NewReader(output).ReadBytes('\n')
		killErr := child.Process.Kill()
		waitErr := child.Wait()
		if readErr != nil || killErr != nil || waitErr == nil {
			t.Fatal("foreground child did not publish and survive until explicit interruption", readErr, killErr, waitErr)
		}
		var report calendarStatus
		if err := json.Unmarshal(line, &report); err != nil || report.Status != "verified" || report.Reused == nil {
			t.Fatal("child did not emit a verified receipt", err)
		}
		return report
	}
	first := publication()
	if *first.Reused {
		t.Fatal("first independent process reused an unexpected publication")
	}
	saved := storageFiles(t, parent)
	second := publication()
	if !*second.Reused || first.Directory != second.Directory || !first.Generated.Equal(second.Generated) || !maps.Equal(saved, storageFiles(t, parent)) {
		t.Fatal("interrupted foreground process rewrote or duplicated an authenticated period")
	}
	calendarCLI(t, nil, "verify", "--site", site, "--directory", first.Directory)
}
