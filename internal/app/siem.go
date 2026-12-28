package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/siemexport"
)

// Parse has already accepted the flags. Count options rather than argument
// strings, since a separate string value can start with a dash itself.
func uniqueSIEMOptions(fs *flag.FlagSet, args []string) bool {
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

func runSIEM(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) > 0 && (args[0] == "import" || args[0] == "import-status") {
		return runSIEMImport(ctx, args, stdout, stderr)
	}
	if len(args) > 0 && (args[0] == "wazuh" || args[0] == "wazuh-status") {
		return runWazuh(ctx, args, stdout, stderr)
	}
	if len(args) > 0 && (args[0] == "deliver" || args[0] == "delivery-status") {
		return runSIEMDelivery(ctx, args, stdout, stderr)
	}
	if len(args) == 0 || args[0] != "pull" && args[0] != "status" {
		return errors.New("siem requires pull, status, deliver, delivery-status, wazuh, wazuh-status, import or import-status")
	}
	var cfg siemexport.Config
	fs := flag.NewFlagSet("siem "+args[0], flag.ContinueOnError)
	// A parsing error may include a mistakenly pasted credential. Help only.
	fs.SetOutput(io.Discard)
	fs.StringVar(&cfg.Directory, "directory", "", "dedicated private export directory")
	if args[0] == "pull" {
		fs.StringVar(&cfg.URL, "url", "", "HTTPS center origin or numeric loopback HTTP origin")
		fs.StringVar(&cfg.TokenFile, "token-file", "", "private SIEM service-account .token file")
		fs.StringVar(&cfg.Format, "format", "ecs", "ecs, elastic or splunk")
		fs.StringVar(&cfg.AcceptStream, "accept-stream", "", "approve this exact new stream UUID")
		fs.StringVar(&cfg.AcceptGap, "accept-gap", "", "approve this exact gap digest")
		fs.IntVar(&cfg.Limit, "limit", 200, "events per page (1..500)")
		fs.IntVar(&cfg.Rate, "rate", 60, "maximum requests per minute (1..120)")
		fs.IntVar(&cfg.Retries, "retries", 3, "retries per page (0..8)")
		fs.IntVar(&cfg.MaxPages, "max-pages", 100, "pages per batch (1..100000)")
		fs.Int64Var(&cfg.MaxBytes, "max-bytes", 1<<30, "total published segment byte limit")
		fs.BoolVar(&cfg.Follow, "follow", false, "continue polling until cancelled")
		fs.DurationVar(&cfg.Interval, "interval", 5*time.Second, "idle poll interval (1s..1h)")
	}
	err := fs.Parse(args[1:])
	if errors.Is(err, flag.ErrHelp) {
		fs.SetOutput(stderr)
		fs.PrintDefaults()
		return nil
	}
	if err != nil || cfg.Directory == "" || fs.NArg() != 0 || !uniqueSIEMOptions(fs, args[1:]) {
		return errors.New("invalid siem flags, see siem pull --help or siem status --help")
	}
	if cfg.Follow {
		conflict := false
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "max-pages" {
				conflict = true
			}
		})
		if conflict {
			return errors.New("choose --follow or --max-pages")
		}
	}
	var report siemexport.Report
	if args[0] == "status" {
		report, err = siemexport.Status(ctx, cfg.Directory)
	} else {
		report, err = siemexport.Pull(ctx, cfg)
	}
	if writeErr := json.NewEncoder(stdout).Encode(report); writeErr != nil {
		return writeErr
	}
	return err
}

func runSIEMDelivery(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	var c siemexport.DeliveryConfig
	fs := flag.NewFlagSet("siem "+args[0], flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&c.Directory, "directory", "", "existing private elastic or splunk directory")
	if args[0] == "deliver" {
		fs.StringVar(&c.URL, "url", "", "dedicated HTTPS receiver origin")
		fs.StringVar(&c.ReceiverIP, "receiver-ip", "", "pin an address for a receiver hostname")
		fs.StringVar(&c.CredentialFile, "credential-file", "", "private receiver .token file")
		fs.StringVar(&c.CAFile, "ca-file", "", "optional private PEM receiver CA file")
		fs.IntVar(&c.Rate, "rate", 60, "requests per minute (1..120)")
		fs.IntVar(&c.MaxRequests, "max-requests", 10, "request budget for this invocation (1..1000)")
		fs.StringVar(&c.ReviewID, "review-id", "", "local issue UUID, use with --decision only")
		fs.StringVar(&c.Decision, "decision", "", "offline reconciliation: retry or received")
	}
	err := fs.Parse(args[1:])
	if errors.Is(err, flag.ErrHelp) {
		fs.SetOutput(stderr)
		fs.PrintDefaults()
		return nil
	}
	if err != nil || c.Directory == "" || fs.NArg() != 0 || !uniqueSIEMOptions(fs, args[1:]) {
		return errors.New("invalid siem delivery flags")
	}
	seen := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { seen[f.Name] = true })
	if seen["review-id"] || seen["decision"] {
		// An explicitly requested review must remain offline, including
		// when the supplied review fields are empty or other flags are zero.
		if c.ReviewID == "" || c.Decision == "" || fs.NFlag() != 3 {
			return errors.New("review requires only --directory, --review-id and --decision")
		}
	}
	var report siemexport.DeliveryReport
	if args[0] == "delivery-status" {
		report, err = siemexport.DeliveryStatus(ctx, c.Directory)
	} else {
		report, err = siemexport.Deliver(ctx, c)
	}
	if writeErr := json.NewEncoder(stdout).Encode(report); writeErr != nil {
		return writeErr
	}
	return err
}
