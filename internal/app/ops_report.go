package app

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/opsreport"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/store"
	_ "modernc.org/sqlite"
)

var (
	errReportRead   = errors.New("current private control database and matching audit identity required")
	errReportOutput = errors.New("private report directory or signed report files unavailable")
	errReportNested = errors.New("choose a private report parent outside completed or staged report directories")
	errReportState  = errors.New("control files changed during reporting or SQLite companions are incomplete. Preserve them and retry after a clean stop or with a ready control service")
	errReportLease  = errors.New("reporting requires a ready control with existing SQLite files or an exclusive maintenance lease with a private control .env after clean shutdown. Use --site for a managed site")
)

type opsOptions struct {
	opsPeriod
	site, state, dir, zone, end, format string
	days                                int
	interval                            time.Duration
}

func runOpsReport(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	verify := len(args) > 0 && args[0] == "verify"
	if verify {
		args = args[1:]
	}
	var c opsOptions
	fs := flag.NewFlagSet("report", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&c.site, "site", "", "site created by setup")
	fs.StringVar(&c.state, "state-dir", "", "existing control state directory")
	fs.StringVar(&c.dir, "directory", "", "private output parent, or one completed report directory for verify")
	if !verify {
		c.flags(fs)
		fs.StringVar(&c.zone, "timezone", "UTC", "IANA site timezone")
		fs.IntVar(&c.days, "days", 7, "number of local calendar days (1..90)")
		fs.StringVar(&c.end, "end", "", "last included local date YYYY-MM-DD, defaults to today so far")
		fs.StringVar(&c.format, "format", "both", "json, html or both")
		fs.DurationVar(&c.interval, "interval", 0, "repeat in foreground after this delay (1m..720h)")
	}
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		fs.SetOutput(stderr)
		fs.PrintDefaults()
		return nil
	} else if err != nil {
		return errors.New("invalid report options")
	}
	if fs.NArg() != 0 || c.dir == "" || c.site != "" && c.state != "" ||
		!verify && c.format != "html" && c.format != "json" && c.format != "both" ||
		c.interval != 0 && (c.interval < time.Minute || c.interval > 720*time.Hour || c.end != "") {
		return errors.New("invalid report options")
	}
	if calendar, err := c.calendarMode(fs, args); err != nil {
		return err
	} else if calendar {
		return c.runCalendar(ctx, stdout, periodClock{now: time.Now, wait: periodWait})
	}
	if !uniqueReportOptions(fs, args) {
		return errors.New("invalid report options")
	}
	cfg, err := controlConfig(c.site, c.state)
	if err != nil || len(cfg.AuditKey) < 32 {
		return errReportRead
	}
	if verify {
		receipt, err := verifyOpsReport(c.dir, cfg.AuditKey)
		if err != nil {
			return err
		}
		return json.NewEncoder(stdout).Encode(receipt.summary())
	}
	for {
		if err := ctx.Err(); err != nil {
			if errors.Is(err, context.Canceled) {
				return nil
			}
			return err
		}
		if err := writeOpsReport(ctx, c, cfg, stdout); err != nil {
			if errors.Is(ctx.Err(), context.Canceled) {
				return nil
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		if c.interval == 0 {
			return nil
		}
		timer := time.NewTimer(c.interval)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
}

func readOpsReport(ctx context.Context, cfg config.Config, w opsreport.Window, now time.Time) (opsreport.Report, error) {
	return readLeasedOpsReport(ctx, cfg, w, now, nil)
}

func readLeasedOpsReport(ctx context.Context, cfg config.Config, w opsreport.Window, now time.Time, scope *opsReportLease) (opsreport.Report, error) {
	var r opsreport.Report
	err := withOpsSnapshot(ctx, cfg, scope, func(tx *sql.Tx) error {
		var err error
		r, err = opsreport.Generate(ctx, tx, w, now, cfg.RetentionDays, []byte(cfg.AuditKey))
		return err
	})
	if err != nil {
		return opsreport.Report{}, err
	}
	return r, nil
}

// Never use store.Open here: it may create, migrate or reconfigure a database.
// Keep all CLI audit receipts outside both the primary and its recovery pair.
func withOpsSnapshot(ctx context.Context, cfg config.Config, scope *opsReportLease, read func(*sql.Tx) error) error {
	path := filepath.Join(cfg.StateDir, "control.db")
	if privatefile.CheckDirectory(cfg.StateDir) != nil {
		return errReportRead
	}
	before, err := privatefile.StatRegular(path)
	if err != nil || before.Size() == 0 {
		return errReportRead
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := privatefile.StatRegular(path + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return errReportRead
		}
	}
	if scope != nil && !scope.matches(ctx, path) {
		return errReportState
	}
	options := url.Values{"mode": {"ro"}, "_pragma": {"query_only(ON)", "trusted_schema(OFF)", "busy_timeout(2500)", "temp_store(MEMORY)"}}
	var cold *retentionInput
	if scope != nil && scope.offline {
		// Even a mode=ro connection to a clean WAL-mode store can create
		// sidecars. Only a verified exclusive maintenance lease permits
		// immutable, never the momentary absence of a WAL by itself.
		source, err := readRetentionInput(ctx, path, before.Size())
		if err != nil || !os.SameFile(before, source.info) || !scope.matches(ctx, path) {
			return errReportState
		}
		cold = &source
		options.Set("immutable", "1")
	}
	dsn, err := sqliteutil.DSN(path, options)
	if err != nil {
		return errReportRead
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return errReportRead
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	view := &store.Store{DB: db, AuditKey: []byte(cfg.AuditKey)}
	var version int
	if db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version) != nil || version != store.SchemaVersion {
		return opsreport.ErrSchema
	}
	err = view.Read(ctx, func(tx *sql.Tx) error {
		if ok, err := view.VerifyAuditTransaction(ctx, tx); err != nil || !ok {
			return errReportRead
		}
		return read(tx)
	})
	if scope != nil && (db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version) != nil || version != store.SchemaVersion) {
		return errReportState
	}
	if db.Close() != nil {
		return errReportRead
	}
	after, statErr := privatefile.StatRegular(path)
	if statErr != nil || !os.SameFile(before, after) {
		return errReportRead
	}
	if cold != nil && (!standaloneQuiet(path) || !cold.unchanged(ctx)) {
		return errReportState
	}
	if scope != nil && !scope.matches(ctx, path) {
		return errReportState
	}
	if errors.Is(err, errPeriodSource) {
		return errPeriodSource
	}
	if err != nil {
		return errReportRead
	}
	return nil
}

type opsReceipt struct {
	Version   int               `json:"schema_version"`
	Generated time.Time         `json:"generated_at"`
	Timezone  string            `json:"timezone"`
	Start     time.Time         `json:"start"`
	End       time.Time         `json:"end_exclusive"`
	Files     map[string]string `json:"sha256"`
	Calendar  *periodReceipt    `json:"calendar,omitempty"`
	MAC       string            `json:"hmac_sha256,omitempty"`
}

func (s opsReceipt) summary() map[string]any {
	result := map[string]any{"status": "verified", "generated_at": s.Generated, "files": len(s.Files)}
	if p := s.Calendar; p != nil {
		result["period"], result["period_start"], result["timezone"] = p.Period, p.StartDate, s.Timezone
		result["start"], result["end_exclusive"], result["format"] = s.Start, s.End, p.Format
		if p.WeekStart != "" {
			result["week_start"] = p.WeekStart
		}
	}
	return result
}

func (s opsReceipt) signature(key string) string {
	s.MAC = ""
	body, _ := json.Marshal(s)
	mac := hmac.New(sha256.New, []byte(key))
	if s.Version == 2 {
		_, _ = mac.Write([]byte("sahara:operations-report:v2\n"))
	} else {
		_, _ = mac.Write([]byte("sahara:operations-report:v1\n"))
	}
	_, _ = mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

func reportDigest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (c opsOptions) readRolling(ctx context.Context, cfg config.Config, window opsreport.Window, now time.Time) (opsreport.Report, error) {
	if c.coldReportSource(cfg.StateDir) {
		lease, err := c.reportAccess(ctx)
		if err != nil {
			return opsreport.Report{}, err
		}
		defer lease.close()
		return readLeasedOpsReport(ctx, cfg, window, now, lease)
	}
	release, err := holdSiteAccess(c.site, cfg.StateDir)
	if err != nil {
		return opsreport.Report{}, err
	}
	defer release()
	return readOpsReport(ctx, cfg, window, now)
}

// The emitted directory is an input to report verify, never a parent for
// subsequent reports. Adding even one subdirectory would break a v2 receipt.
func (c opsOptions) checkReportParent(state string) error {
	if strings.HasPrefix(filepath.FromSlash(c.dir), `\\`) || outsideControl(state, c.dir) != nil {
		return errControlOutput
	}
	parent, err := filepath.Abs(c.dir)
	if err != nil {
		return errReportOutput
	}
	for {
		if _, err := os.Lstat(parent); err == nil {
			break
		} else if !errors.Is(err, os.ErrNotExist) || filepath.Dir(parent) == parent {
			return errReportOutput
		}
		parent = filepath.Dir(parent)
	}
	parent, err = filepath.EvalSymlinks(parent)
	if err != nil {
		return errReportOutput
	}
	if c.period != "" && !separateUpdateRoot(filepath.Join(parent, "report")) {
		return errControlOutput
	}
	for {
		if _, err := os.Lstat(filepath.Join(parent, "receipt.json")); !errors.Is(err, os.ErrNotExist) ||
			strings.HasPrefix(filepath.Base(parent), ".pending-operations-") {
			return errReportNested
		}
		if filepath.Dir(parent) == parent {
			break
		}
		parent = filepath.Dir(parent)
	}
	return nil
}

func writeOpsReport(ctx context.Context, c opsOptions, cfg config.Config, out io.Writer) error {
	if err := c.checkReportParent(cfg.StateDir); err != nil {
		return err
	}
	now := time.Now()
	window, err := opsreport.NewWindow(c.zone, c.end, c.days, now)
	if err != nil {
		return err
	}
	request, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	r, err := c.readRolling(request, cfg, window, now)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := c.checkReportParent(cfg.StateDir); err != nil {
		return err
	}
	if privatefile.MkdirAll(c.dir) != nil || privatefile.CheckDirectory(c.dir) != nil {
		return errReportOutput
	}
	if err := c.checkReportParent(cfg.StateDir); err != nil {
		return err
	}
	parent, err := storage.CanonicalDirectory(c.dir)
	if err != nil || outsideControl(cfg.StateDir, parent) != nil {
		return errReportOutput
	}
	dir, err := privatefile.MkdirTemp(parent, now.UTC().Format("operations-20060102T150405Z-"))
	if err != nil {
		return errReportOutput
	}
	receipt, err := writeOpsFiles(dir, c.format, cfg.AuditKey, r, nil)
	if err != nil {
		return err
	}
	result := receipt.summary()
	result["directory"] = dir
	return json.NewEncoder(out).Encode(result)
}

func writeOpsFiles(dir, selection, key string, r opsreport.Report, calendar *periodReceipt) (opsReceipt, error) {
	window := r.Window
	receipt := opsReceipt{Version: 1, Generated: r.Generated, Timezone: window.Timezone, Start: window.Start, End: window.End, Files: map[string]string{}}
	if calendar != nil {
		receipt.Version, receipt.Calendar = 2, calendar
	}
	for _, format := range []string{"json", "html"} {
		if selection != "both" && selection != format {
			continue
		}
		data, err := opsreport.Render(r, format)
		if err != nil {
			return opsReceipt{}, errReportOutput
		}
		name := "operations." + format
		if privatefile.WriteExclusive(filepath.Join(dir, name), data) != nil {
			return opsReceipt{}, errReportOutput
		}
		receipt.Files[name] = reportDigest(data)
	}
	receipt.MAC = receipt.signature(key)
	raw, err := json.MarshalIndent(receipt, "", "  ")
	if err != nil || privatefile.WriteExclusive(filepath.Join(dir, "receipt.json"), raw) != nil {
		return opsReceipt{}, errReportOutput
	}
	return verifyOpsReport(dir, key)
}

func opsFile(path string) ([]byte, error) {
	const limit = 1 << 20
	file, err := storage.OpenPrivate(path)
	if err != nil {
		return nil, errReportOutput
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Size() <= 0 || info.Size() > limit {
		return nil, errReportOutput
	}
	body, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(body)) != info.Size() {
		return nil, errReportOutput
	}
	current, err := storage.OpenPrivate(path)
	if err != nil {
		return nil, errReportOutput
	}
	stat, statErr := current.Stat()
	if current.Close() != nil || statErr != nil || !os.SameFile(info, stat) ||
		stat.Size() != info.Size() || !stat.ModTime().Equal(info.ModTime()) {
		return nil, errReportOutput
	}
	return body, nil
}

func verifyOpsReport(dir, key string) (opsReceipt, error) {
	var receipt opsReceipt
	if privatefile.CheckDirectory(dir) != nil {
		return receipt, errReportOutput
	}
	raw, err := opsFile(filepath.Join(dir, "receipt.json"))
	if err != nil || scenario.CheckJSON(raw) != nil || json.Unmarshal(raw, &receipt) != nil || (receipt.Version != 1 && receipt.Version != 2) || (receipt.Version == 2) != (receipt.Calendar != nil) ||
		len(receipt.Files) < 1 || len(receipt.Files) > 2 || !hmac.Equal([]byte(receipt.MAC), []byte(receipt.signature(key))) {
		return receipt, errReportOutput
	}
	if receipt.Calendar != nil && !receipt.calendarValid(dir, raw) {
		return receipt, errReportOutput
	}
	for name, sum := range receipt.Files {
		if name != "operations.json" && name != "operations.html" {
			return receipt, errReportOutput
		}
		body, err := opsFile(filepath.Join(dir, name))
		if err != nil || reportDigest(body) != sum {
			return receipt, errReportOutput
		}
	}
	return receipt, nil
}
