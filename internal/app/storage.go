package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
)

const storageScopeUsage = "(--site DIR | --state-dir DIR [--config-dir DIR]) [--backup-dir DIR] [--replica FILE] [--baseline FILE] [--max-snapshot-mib N]"
const storageRetainUsage = "sahara storage retain (--site DIR | --state-dir DIR) --key FILE.key --archive NEW.tar.age [--apply]\n" +
	"  sahara storage retain --state-dir DIR --key FILE.key --archive FILE.tar.age --verify --archive-sha256 HEX [--checkpoint-dir NEW_DIR]"

func runStorage(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) > 0 && args[0] == "retain" {
		return runStorageRetention(ctx, args[1:], stdout, stderr)
	}
	if len(args) == 0 || args[0] != "report" && args[0] != "check" {
		return errors.New("usage: sahara storage report|check " + storageScopeUsage + "\n  " + storageRetainUsage)
	}
	flags := flag.NewFlagSet("storage "+args[0], flag.ContinueOnError)
	flags.SetOutput(stderr)
	var thresholds storage.Thresholds
	var format string
	if args[0] == "check" {
		flags.IntVar(&thresholds.WarnPercent, "warn-percent", 80, "warn at this percentage of each known quota")
		flags.IntVar(&thresholds.CriticalPercent, "critical-percent", 95, "critical pressure at this percentage of each known quota")
		flags.IntVar(&thresholds.WarnDays, "warn-days", 7, "warn if measured growth reaches a limit within this many days")
		flags.Int64Var(&thresholds.MinFreeMiB, "min-free-mib", 256, "minimum available MiB per measured path, never lowers the configured reserve")
		flags.DurationVar(&thresholds.QueueAge, "queue-age", 15*time.Minute, "warn on unacknowledged items this old")
		flags.DurationVar(&thresholds.BackupAge, "backup-age", 0, "maximum age of the verified control checkpoint rehearsal, 0 disables")
		flags.StringVar(&format, "format", "json", "json or prometheus")
	}
	site := flags.String("site", "", "private site created by setup")
	state := flags.String("state-dir", "", "existing private state directory")
	profile := flags.String("config-dir", "", "private directory with the matching .env for --state-dir")
	var opts storage.Options
	flags.StringVar(&opts.BackupDir, "backup-dir", "", "separate private backups or archives directory")
	flags.StringVar(&opts.Replica, "replica", "", "optional local recovery replica file (size only)")
	flags.StringVar(&opts.Baseline, "baseline", "", "earlier private storage report from this same deployment and scope")
	limit := flags.Int64("max-snapshot-mib", 128, "maximum combined source database and nonempty WAL MiB per private temporary copy, 0 disables copying")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if args[0] == "check" {
		if err := thresholds.Validate(); err != nil {
			return err
		}
		if format != "json" && format != "prometheus" {
			return errors.New("choose json or prometheus")
		}
	}
	if flags.NArg() != 0 || (*site == "") == (*state == "") || (*site != "" && *profile != "") || *limit < 0 || *limit > 8192 {
		return errors.New("choose one of --site and --state-dir, --config-dir only with --state-dir, and --max-snapshot-mib from 0 to 8192")
	}
	opts.MaxSnapshotBytes = *limit << 20
	opts.Settings = map[string]config.Config{}
	root := *state
	if *site != "" {
		root = *site
		opts.Site = true
	}
	var err error
	opts.Root, err = storage.CanonicalDirectory(root)
	if err != nil {
		return storage.ErrUnsafe
	}
	if opts.Site {
		siteConfig, err := readLocalSite(opts.Root)
		if err != nil {
			return errors.New("storage report requires a valid private local site")
		}
		for _, role := range localRoles {
			cfg, err := siteConfig.roleConfig(opts.Root, role)
			if err != nil {
				return errors.New("cannot validate private site role profiles")
			}
			opts.Settings[role] = cfg
		}
	} else {
		dir := opts.Root
		if *profile != "" {
			dir, err = storage.CanonicalDirectory(*profile)
			if err != nil {
				return storage.ErrUnsafe
			}
		}
		// Never fall back to a different site's environment or current directory.
		info, err := privatefile.StatRegular(filepath.Join(dir, ".env"))
		if err == nil && info.Size() <= 64<<10 {
			cfg, err := config.LoadDirectory(dir)
			if err != nil {
				return errors.New("storage report cannot validate the private .env")
			}
			cfg.StateDir = opts.Root
			opts.Settings["state"] = cfg
		} else if *profile != "" || !errors.Is(err, os.ErrNotExist) {
			return storage.ErrUnsafe
		}
	}
	report, err := storage.Inspect(ctx, opts)
	if err != nil {
		return err
	}
	if args[0] == "check" {
		check := storage.Assess(report, opts, thresholds)
		if format == "prometheus" {
			err = check.Prometheus(stdout)
		} else {
			err = json.NewEncoder(stdout).Encode(check)
		}
		if err != nil {
			return err
		}
		if check.State != "ok" {
			return errors.New("storage check reported " + check.State + "; inspect findings")
		}
		return nil
	}
	if err := json.NewEncoder(stdout).Encode(report); err != nil {
		return err
	}
	if !report.Complete {
		return errors.New("partial storage report; check domain status and warnings")
	}
	return nil
}
