package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/quarantine"
)

const quarantineHelp = `Separate, offline, encrypted sample storage. Never runs, uploads or
returns the submitted file. Use only approved synthetic or authorized local data.

All actions require --directory ABS_PRIVATE_VAULT --key ABS_FILE.qkey
Use separate local folders for the vault, the key and the input.
  init    [--capacity-mib 1..256] [--retain-days 1..365]    (new paths, defaults 64 and 30)
  verify  [--head SHA256]                                  (verify every retained item)
  import  --head SHA256 --file ABS_FILE.sample --sha256 SHA256 --event-id UUID [--custodian UUID]
  analysis --id UUID --head SHA256 --file ABS_FILE.analysis.json --sha256 REPORT_SHA256 --custodian UUID
  list    [--head SHA256] [--event-id UUID] [--sha256 SHA256] [--limit 1..100]
          [--filter all|retained|pending|held|due|eligible|expired]
          [--offset N --as-of UTC_TIMESTAMP --head SHA256]
  show    --id UUID [--head SHA256]
  review  --id UUID --head SHA256 --decision benign|suspicious|inconclusive
  hold    --id UUID --head SHA256
  unhold  --id UUID --head SHA256
  expire  --id UUID --head SHA256 --confirm-sha256 SHA256

verify, list and show support --html NEW_PRIVATE_REPORT.quarantine.html.
Use a separate private folder. HTML omits the supplied digest and event ID.

Save each new head separately. Event IDs and review results are local operator
statements. Expiry permanently removes the retained copy, leaving audit metadata
and the submitted file at its original location. No automatic collection or expiry.
`

var errQuarantineArgs = errors.New("invalid quarantine arguments; see sahara quarantine --help")

func quarantineArgs(args []string, html *string) (quarantine.Request, error) {
	if len(args) < 1 || len(args) > 23 {
		return quarantine.Request{}, errQuarantineArgs
	}
	q := quarantine.Request{Action: args[0]}
	fs := flag.NewFlagSet("quarantine", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	switch q.Action {
	case "verify", "show", "list":
		fs.StringVar(html, "html", "", "new private offline report")
	}
	fs.StringVar(&q.Directory, "directory", "", "vault directory")
	fs.StringVar(&q.Key, "key", "", "separate key file")
	if q.Action != "init" {
		fs.StringVar(&q.Head, "head", "", "last independently retained cursor")
	}
	var asOf string
	switch q.Action {
	case "init":
		fs.IntVar(&q.CapacityMiB, "capacity-mib", 64, "max retained bytes in MiB")
		fs.IntVar(&q.RetentionDays, "retain-days", 30, "retention in UTC days")
	case "verify":
	case "analysis":
		fs.StringVar(&q.ID, "id", "", "retained sample identifier")
		fs.StringVar(&q.Input, "file", "", "authorized static analysis JSON")
		fs.StringVar(&q.SHA256, "sha256", "", "independent digest of report")
		fs.StringVar(&q.Custodian, "custodian", "", "responsible custodian UUID")
	case "import", "list":
		fs.StringVar(&q.EventID, "event-id", "", "operator supplied event ID")
		fs.StringVar(&q.SHA256, "sha256", "", "digest of the approved file")
		if q.Action == "import" {
			fs.StringVar(&q.Input, "file", "", "approved local file")
			fs.StringVar(&q.Custodian, "custodian", "", "responsible custodian UUID")
		} else {
			fs.StringVar(&q.Filter, "filter", "retained", "selection")
			fs.IntVar(&q.Limit, "limit", 25, "page length")
			fs.IntVar(&q.Offset, "offset", 0, "page start")
			fs.StringVar(&asOf, "as-of", "", "time on first page")
		}
	case "show", "review", "hold", "unhold", "expire":
		fs.StringVar(&q.ID, "id", "", "sample identifier")
		if q.Action == "review" {
			fs.StringVar(&q.Review, "decision", "", "local review")
		}
		if q.Action == "expire" {
			fs.StringVar(&q.SHA256, "confirm-sha256", "", "digest of the retained sample")
		}
	default:
		return quarantine.Request{}, errQuarantineArgs
	}
	// All options take one value. Reject duplicate and empty options rather
	// than silently letting a second path or confirmation replace the first.
	seen := make(map[string]bool)
	for i := 1; i < len(args); i++ {
		name, value, inline := strings.Cut(args[i], "=")
		if !strings.HasPrefix(name, "--") || fs.Lookup(name[2:]) == nil || seen[name] {
			return quarantine.Request{}, errQuarantineArgs
		}
		seen[name] = true
		if !inline {
			i++
			if i == len(args) {
				return quarantine.Request{}, errQuarantineArgs
			}
			value = args[i]
		}
		if value == "" || len(value) > 8192 || strings.HasPrefix(value, "--") {
			return quarantine.Request{}, errQuarantineArgs
		}
	}
	if fs.Parse(args[1:]) != nil || fs.NArg() != 0 {
		return quarantine.Request{}, errQuarantineArgs
	}
	if asOf != "" {
		at, err := time.Parse(time.RFC3339Nano, asOf)
		if err != nil || at.IsZero() || at.UTC().Format(time.RFC3339Nano) != asOf {
			return quarantine.Request{}, errQuarantineArgs
		}
		q.AsOf = at
	}
	return q, nil
}

func runQuarantine(ctx context.Context, args []string, stdout io.Writer) error {
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
		_, err := io.WriteString(stdout, quarantineHelp)
		return err
	}
	var html string
	q, err := quarantineArgs(args, &html)
	if err != nil {
		return err
	}
	paths := []string{q.Directory, filepath.Dir(q.Key)}
	var destination backupFolder
	if html != "" {
		if !strings.HasSuffix(html, ".quarantine.html") || filepath.Base(html) == ".quarantine.html" || privateDirLocation(html) != "" {
			return quarantine.ErrPrivate
		}
		if _, err = os.Lstat(html); !errors.Is(err, os.ErrNotExist) {
			return quarantine.ErrPrivate
		}
		paths = append(paths, filepath.Dir(html))
	}
	if privateDirLocation(q.Key) != "" {
		return quarantine.ErrPrivate
	}
	if q.Input != "" {
		if privateDirLocation(q.Input) != "" {
			return quarantine.ErrPrivate
		}
		paths = append(paths, filepath.Dir(q.Input))
	}
	if !separateBackupPaths(paths...) {
		return quarantine.ErrPrivate
	}
	folders := make([]backupFolder, 0, len(paths))
	for i, path := range paths {
		folder, err := planBackupFolder(path)
		if err != nil || folder.create != (i == 0 && q.Action == "init") {
			return quarantine.ErrPrivate
		}
		folders = append(folders, folder)
		if html != "" && i == 2 {
			destination = folder
		}
	}
	if checkBackupFolders(ctx, folders...) != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return quarantine.ErrPrivate
	}
	for _, folder := range folders {
		if !outsideSitesHistory(filepath.Join(folder.path, "output")) {
			return quarantine.ErrPrivate
		}
	}
	result, err := quarantine.Run(ctx, q)
	if err != nil {
		return err
	}
	if html != "" {
		raw, err := quarantineReportHTML(q, result)
		stable := func() bool {
			return destination.check(ctx) == nil && outsideSitesHistory(html)
		}
		if err != nil || !stable() || privatefile.WriteExclusive(html, raw) != nil ||
			!stable() || syncUpdateDir(destination.path) != nil {
			return errors.New("quarantine: unable to publish the private report")
		}
	}
	if err = json.NewEncoder(stdout).Encode(result); err != nil {
		return errors.New("quarantine: output incomplete; verify the current head before retrying")
	}
	return nil
}
