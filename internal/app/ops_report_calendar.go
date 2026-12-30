package app

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/opsreport"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/google/uuid"
)

var (
	errPeriodOptions  = errors.New("calendar reports require --period day|week|month, --timezone and one of --site or --state-dir. Specify --week-start for weeks only. Use at most one of --period-start and --follow. Omit --days, --end and --interval")
	errPeriodConflict = errors.New("existing calendar output is incomplete or differs in identity, period or format. Preserve it and run report verify before choosing a new private output directory")
	errPeriodSource   = errors.New("calendar report requires a nonempty verified audit history and an unchanged control data stream")
	errPeriodGap      = errors.New("local calendar moved backwards or skipped a reporting period. Check the clock and use --period-start for each missing completed period")
)

type opsPeriod struct {
	period, weekStart, pinned string
	follow                    bool
}

func (p *opsPeriod) flags(fs *flag.FlagSet) {
	fs.StringVar(&p.period, "period", "", "last completed local day, week or month (requires explicit --timezone)")
	fs.StringVar(&p.weekStart, "week-start", "", "first weekday, monday through sunday (required for week only)")
	fs.StringVar(&p.pinned, "period-start", "", "first local date of one completed period to recover, YYYY-MM-DD")
	fs.BoolVar(&p.follow, "follow", false, "check for newly completed periods each minute in the foreground")
}

func uniqueReportOptions(fs *flag.FlagSet, args []string) bool {
	count := 0
	for i := 0; i < len(args); i++ {
		name, _, inline := strings.Cut(strings.TrimLeft(args[i], "-"), "=")
		f := fs.Lookup(name)
		if f == nil {
			continue
		}
		count++
		if b, ok := f.Value.(interface{ IsBoolFlag() bool }); !inline && (!ok || !b.IsBoolFlag()) {
			i++
		}
	}
	return count == fs.NFlag()
}

func (c opsOptions) calendarMode(fs *flag.FlagSet, args []string) (bool, error) {
	seen := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { seen[f.Name] = true })
	if !seen["period"] && !seen["week-start"] && !seen["period-start"] && !seen["follow"] {
		return false, nil
	}
	if !uniqueReportOptions(fs, args) || !seen["timezone"] || seen["site"] == seen["state-dir"] || (c.site == "") == (c.state == "") ||
		c.period == "" || seen["days"] || seen["end"] || seen["interval"] ||
		seen["week-start"] != (c.period == "week") || seen["period-start"] && (c.pinned == "" || seen["follow"]) {
		return false, errPeriodOptions
	}
	return true, nil
}

// Times are obtained from the process clock. Tests substitute an in-memory
// calendar and never alter the host clock, run a daemon or register a job.
type periodClock struct {
	now  func() time.Time
	wait func(context.Context, time.Duration) error
}

func periodWait(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (c opsOptions) runCalendar(ctx context.Context, out io.Writer, clock periodClock) error {
	var previous opsreport.Window
	var origin string
	for {
		if err := ctx.Err(); err != nil {
			if c.follow && errors.Is(err, context.Canceled) {
				return nil
			}
			return err
		}
		now := clock.now()
		w, err := opsreport.NewCalendarWindow(c.zone, c.period, c.weekStart, c.pinned, now)
		if err != nil {
			return err
		}
		if previous.Calendar == nil || !w.Start.Equal(previous.Start) {
			if previous.Calendar != nil && !previous.End.Equal(w.Start) {
				return errPeriodGap
			}
			origin, err = c.writeCalendar(ctx, out, w, now, origin)
			if err != nil {
				if c.follow && errors.Is(ctx.Err(), context.Canceled) {
					return nil
				}
				return err
			}
			previous = w
		}
		if !c.follow {
			return nil
		}
		// Align with the next wall-clock minute, never a duration after
		// completion. Do not hold any site or database lease while waiting.
		delay := now.Truncate(time.Minute).Add(time.Minute).Sub(clock.now().Round(0))
		if delay <= 0 || delay > time.Minute {
			continue
		}
		if err := clock.wait(ctx, delay); err != nil {
			if errors.Is(err, context.Canceled) {
				return nil
			}
			return err
		}
	}
}

type periodReceipt struct {
	Period        string    `json:"period"`
	WeekStart     string    `json:"week_start,omitempty"`
	StartDate     string    `json:"start_date"`
	PreviousStart time.Time `json:"previous_start"`
	Format        string    `json:"format"`
	Binding       string    `json:"source_binding"`
}

func periodName(w opsreport.Window) string {
	name := "operations-" + w.Calendar.Period + "-" + w.Calendar.StartDate + "-" + strings.ReplaceAll(w.Timezone, "/", ".")
	if w.Calendar.WeekStart != "" {
		name += "-" + w.Calendar.WeekStart
	}
	return name
}

// Use a different binding per named period. The stream UUID stays local
// and an offline receipt alone cannot identify a current live source.
func periodBinding(key, stream, scope string) string {
	mac := hmac.New(sha256.New, []byte(key))
	_, _ = mac.Write([]byte("sahara:operations-calendar-stream:v1\n" + stream + "\n" + scope))
	return hex.EncodeToString(mac.Sum(nil))
}

// A restarted foreground schedule authenticates the published sequence for
// its own calendar in this private output directory. A historical backfill
// is permitted only through the explicit pinned-period entrypoint.
func (c opsOptions) followContinuation(ctx context.Context, parent, key, stream string, w opsreport.Window) error {
	entries, err := os.ReadDir(parent)
	if err != nil {
		return errReportOutput
	}
	prefix := "operations-" + w.Calendar.Period + "-"
	suffix := "-" + strings.ReplaceAll(w.Timezone, "/", ".")
	if w.Calendar.WeekStart != "" {
		suffix += "-" + w.Calendar.WeekStart
	}
	var previous *opsReceipt
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := entry.Name()
		if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, suffix) {
			continue
		}
		date := strings.TrimSuffix(strings.TrimPrefix(name, prefix), suffix)
		if parsed, err := time.Parse("2006-01-02", date); err != nil || parsed.Format("2006-01-02") != date {
			continue
		}
		// ReadDir orders names. For this exact prefix and suffix the ISO
		// calendar dates are ordered the same way as the completed periods.
		receipt, err := verifyOpsReport(filepath.Join(parent, name), key)
		if err != nil || receipt.Calendar == nil || receipt.Timezone != w.Timezone ||
			receipt.Calendar.Period != c.period || receipt.Calendar.WeekStart != c.weekStart ||
			receipt.Calendar.StartDate != date || receipt.Calendar.Format != c.format {
			return errPeriodConflict
		}
		if !hmac.Equal([]byte(receipt.Calendar.Binding), []byte(periodBinding(key, stream, name))) {
			return errPeriodSource
		}
		if previous != nil && !previous.End.Equal(receipt.Start) {
			return errPeriodGap
		}
		previous = &receipt
	}
	if previous != nil && !previous.Start.Equal(w.Start) && !previous.End.Equal(w.Start) {
		return errPeriodGap
	}
	return nil
}

func (r opsReceipt) calendarValid(dir string, raw []byte) bool {
	p := r.Calendar
	if p == nil || p.StartDate == "" || !proofDigest(p.Binding) {
		return false
	}
	w, err := opsreport.NewCalendarWindow(r.Timezone, p.Period, p.WeekStart, p.StartDate, r.Generated)
	// Validate both the instant and its signed local offset, even if a
	// timezone rule was changed after the publication.
	if err != nil || w.Start.Format(time.RFC3339Nano) != r.Start.Format(time.RFC3339Nano) ||
		w.End.Format(time.RFC3339Nano) != r.End.Format(time.RFC3339Nano) ||
		w.PreviousStart.Format(time.RFC3339Nano) != p.PreviousStart.Format(time.RFC3339Nano) {
		return false
	}
	_, hasJSON := r.Files["operations.json"]
	_, hasHTML := r.Files["operations.html"]
	if p.Format != "both" && p.Format != "json" && p.Format != "html" ||
		hasJSON != (p.Format != "html") || hasHTML != (p.Format != "json") {
		return false
	}
	canonical, err := json.MarshalIndent(r, "", "  ")
	if err != nil || !bytes.Equal(canonical, raw) {
		return false
	}
	// A calendar directory is an immutable publication. No stale files or
	// unexpected payloads are part of the verified hand-off.
	d, err := os.Open(dir)
	if err != nil {
		return false
	}
	defer d.Close()
	names, err := d.Readdirnames(4)
	if err != nil || len(names) != 1+len(r.Files) {
		return false
	}
	for _, name := range names {
		if _, ok := r.Files[name]; !ok && name != "receipt.json" {
			return false
		}
		f, err := storage.OpenPrivate(filepath.Join(dir, name))
		if err != nil {
			return false
		}
		if f.Close() != nil {
			return false
		}
	}
	return true
}

func (c opsOptions) writeCalendar(ctx context.Context, out io.Writer, w opsreport.Window, now time.Time, origin string) (string, error) {
	startingFollow := c.follow && origin == ""
	request, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	scope, err := c.reportAccess(request)
	if err != nil {
		return "", err
	}
	defer scope.close()
	cfg, err := controlConfig(c.site, c.state)
	if err != nil || len(cfg.AuditKey) < 32 {
		return "", errReportRead
	}
	if err := c.checkReportParent(cfg.StateDir); err != nil {
		return "", err
	}
	name := periodName(w)
	_, err = os.Lstat(filepath.Join(c.dir, name))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", errReportOutput
	}
	exists := err == nil
	var r opsreport.Report
	var stream string
	err = withOpsSnapshot(request, cfg, scope, func(tx *sql.Tx) error {
		var anchored bool
		if err := tx.QueryRowContext(request, "SELECT uuid, EXISTS(SELECT 1 FROM audit) FROM siem_stream WHERE id=1").Scan(&stream, &anchored); err != nil || !anchored {
			return errPeriodSource
		}
		id, err := uuid.Parse(stream)
		if err != nil || id == uuid.Nil || id.String() != stream {
			return errPeriodSource
		}
		binding := periodBinding(cfg.AuditKey, stream, "follow")
		if origin != "" && !hmac.Equal([]byte(origin), []byte(binding)) {
			return errPeriodSource
		}
		origin = binding
		if exists {
			return nil
		}
		r, err = opsreport.Generate(request, tx, w, now, cfg.RetentionDays, []byte(cfg.AuditKey))
		return err
	})
	if err != nil {
		return "", err
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err := c.checkReportParent(cfg.StateDir); err != nil {
		return "", err
	}
	if privatefile.MkdirAll(c.dir) != nil {
		return "", errReportOutput
	}
	if err := c.checkReportParent(cfg.StateDir); err != nil {
		return "", err
	}
	parent, err := storage.CanonicalDirectory(c.dir)
	if err != nil || outsideControl(cfg.StateDir, parent) != nil {
		return "", errReportOutput
	}
	if startingFollow {
		if err := c.followContinuation(request, parent, cfg.AuditKey, stream, w); err != nil {
			return "", err
		}
	}
	dir := filepath.Join(parent, name)
	seal := &periodReceipt{
		Period: c.period, WeekStart: c.weekStart, StartDate: w.Calendar.StartDate,
		PreviousStart: w.PreviousStart, Format: c.format, Binding: periodBinding(cfg.AuditKey, stream, name),
	}
	published := false
	if !exists {
		published, err = c.publishCalendar(ctx, cfg, r, dir, seal)
		if err != nil {
			return "", err
		}
	}
	// Recheck the winner even when it was another invocation. Never replace
	// a previous report, merge different formats or infer success from a name.
	receipt, err := verifyOpsReport(dir, cfg.AuditKey)
	if err != nil || receipt.Calendar == nil || receipt.Timezone != w.Timezone || receipt.Calendar.Format != c.format ||
		receipt.Calendar.Period != c.period || receipt.Calendar.WeekStart != c.weekStart || receipt.Calendar.StartDate != seal.StartDate ||
		!receipt.Start.Equal(w.Start) || !receipt.End.Equal(w.End) || !receipt.Calendar.PreviousStart.Equal(w.PreviousStart) ||
		!hmac.Equal([]byte(receipt.Calendar.Binding), []byte(seal.Binding)) {
		return "", errPeriodConflict
	}
	result := receipt.summary()
	result["directory"], result["reused"] = dir, !published
	// A blocked output pipe must not hold the maintenance lease.
	scope.close()
	return origin, json.NewEncoder(out).Encode(result)
}

func (c opsOptions) publishCalendar(ctx context.Context, cfg config.Config, r opsreport.Report, dir string, seal *periodReceipt) (bool, error) {
	parent := filepath.Dir(dir)
	stage, err := privatefile.MkdirTemp(parent, ".pending-operations-")
	if err != nil {
		return false, errReportOutput
	}
	published := false
	defer func() {
		if !published {
			for _, name := range []string{"operations.json", "operations.html", "receipt.json"} {
				_ = os.Remove(filepath.Join(stage, name))
			}
			_ = os.Remove(stage)
		}
	}()
	if _, err := writeOpsFiles(stage, c.format, cfg.AuditKey, r, seal); err != nil || syncUpdateDir(stage) != nil {
		return false, errReportOutput
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if _, err := os.Lstat(dir); err == nil {
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, errReportOutput
	}
	// Staging and final directories share a private parent and volume. Every
	// publisher moves a nonempty directory, so no winner can be replaced.
	if os.Rename(stage, dir) != nil {
		if _, err := os.Lstat(dir); err == nil {
			return false, nil
		}
		return false, errReportOutput
	}
	published = true
	if syncUpdateDir(parent) != nil {
		return false, errReportOutput
	}
	return true, nil
}
