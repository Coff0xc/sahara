package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/httpserver"
	"github.com/Coff0xc/sahara/internal/trial"
)

func runTrial(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("trial requires run, create, adapter, normal-observations, status, list, seal, export, backup, restore, abort, or verify")
	}
	switch args[0] {
	case "run":
		return runTrialSelfTest(ctx, args[1:], stdout, stderr)
	case "verify":
		return runVerifyReport(ctx, args[1:], stdout, stderr)
	case "create":
		return runTrialCreate(ctx, args[1:], stdout, stderr)
	case "normal-observations":
		return runTrialNormalObservations(ctx, args[1:], stdout, stderr)
	case "adapter":
		return runTrialAdapter(ctx, args[1:], stdout, stderr)
	case "status":
		return runTrialStatus(ctx, args[1:], stdout, stderr)
	case "list":
		return runTrialList(ctx, args[1:], stdout, stderr)
	case "seal":
		return runTrialSeal(ctx, args[1:], stdout, stderr)
	case "export":
		return runTrialExport(ctx, args[1:], stdout, stderr)
	case "backup":
		return runTrialBackup(ctx, args[1:], stdout, stderr)
	case "restore":
		return runTrialRestore(ctx, args[1:], stdout, stderr)
	case "abort":
		return runTrialAbort(ctx, args[1:], stdout, stderr)
	default:
		return errors.New("trial requires run, create, adapter, normal-observations, status, list, seal, export, backup, restore, abort, or verify")
	}
}

func runTrialSelfTest(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("trial run", flag.ContinueOnError)
	flags.SetOutput(stderr)
	mode := flags.String("mode", "", "trial mode: selftest")
	output := flags.String("output", "", "new signed trial report path")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *mode != "selftest" || *output == "" {
		return errors.New("trial run requires --mode selftest and --output FILE")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	cfg, err := config.Load("")
	if err != nil {
		return err
	}
	if err := requireAuditKey(cfg); err != nil {
		return err
	}
	report, err := trial.SelfTest(time.Now().UTC(), control.Version, []byte(cfg.AuditKey))
	if err != nil {
		return err
	}
	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	if err := writeExclusiveFile(*output, raw); err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, "Created synthetic trial report. Verify it with sahara trial verify.")
	return err
}

func runTrialCreate(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	cfg, err := config.Load("")
	if err != nil {
		return err
	}
	flags := flag.NewFlagSet("trial create", flag.ContinueOnError)
	flags.SetOutput(stderr)
	harness := flags.String("harness", "", "runtime harness identifier")
	source := flags.String("source", "", "evidence source: shell_proxy, mcp_proxy, browser_cdp, framework_callback, or external_import")
	boundary := flags.String("boundary", "", "expected control/treatment boundary")
	endpoint := flags.String("endpoint", "http://127.0.0.1:"+strconv.Itoa(cfg.TrialPort), "adapter-facing controller endpoint")
	ttl := flags.Duration("ttl", 24*time.Hour, "capability validity period (1m through 720h)")
	output := flags.String("provision", "", "new one-time capability file")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *harness == "" || *source == "" || *boundary == "" || *output == "" {
		return errors.New("trial create requires --harness, --source, --boundary, and --provision")
	}
	if err := requireAuditKey(cfg); err != nil {
		return err
	}
	controller, err := trial.OpenController(ctx, filepath.Join(cfg.StateDir, "trials.db"), []byte(cfg.AuditKey))
	if err != nil {
		return err
	}
	defer controller.Close()
	provision, err := controller.CreateTrial(ctx, trial.CreateInput{
		HarnessID: *harness, EvidenceSource: *source,
		ExpectedBoundary: *boundary, Endpoint: *endpoint, TTL: *ttl,
	})
	if err != nil {
		return err
	}
	raw, err := json.MarshalIndent(provision, "", "  ")
	if err != nil {
		_ = controller.DiscardUnenrolled(context.Background(), provision.TrialID)
		return err
	}
	raw = append(raw, '\n')
	if err := writeExclusiveFile(*output, raw); err != nil {
		_ = controller.DiscardUnenrolled(context.Background(), provision.TrialID)
		return fmt.Errorf("write trial provision: %w", err)
	}
	_, err = fmt.Fprintf(stdout, "Created trial %s. The capability secret is only in %s.\n", provision.TrialID, *output)
	return err
}

func runTrialStatus(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("trial status", flag.ContinueOnError)
	flags.SetOutput(stderr)
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 1 {
		return errors.New("trial status requires one trial id")
	}
	_, controller, err := openTrialCLI(ctx)
	if err != nil {
		return err
	}
	defer controller.Close()
	status, err := controller.Status(ctx, flags.Arg(0))
	if err != nil {
		return err
	}
	return writeIndentedJSON(stdout, status)
}

func runTrialList(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("trial list", flag.ContinueOnError)
	flags.SetOutput(stderr)
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("trial list accepts no positional arguments")
	}
	_, controller, err := openTrialCLI(ctx)
	if err != nil {
		return err
	}
	defer controller.Close()
	items, err := controller.List(ctx)
	if err != nil {
		return err
	}
	return writeIndentedJSON(stdout, map[string]any{"items": items})
}

func runTrialSeal(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("trial seal", flag.ContinueOnError)
	flags.SetOutput(stderr)
	output := flags.String("output", "", "new sealed report path")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 1 || *output == "" {
		return errors.New("trial seal requires one trial id and --output FILE")
	}
	if _, err := os.Lstat(*output); err == nil {
		return errors.New("trial seal refuses to overwrite an existing report")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	_, controller, err := openTrialCLI(ctx)
	if err != nil {
		return err
	}
	defer controller.Close()
	report, err := controller.Seal(ctx, flags.Arg(0))
	if err != nil {
		return err
	}
	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	if err := writeExclusiveFile(*output, raw); err != nil {
		return fmt.Errorf("trial is sealed and the report is stored in the controller ledger; recover it with trial export: %w", err)
	}
	_, err = fmt.Fprintf(stdout, "Sealed trial %s into %s. Verify it with sahara trial verify.\n", flags.Arg(0), *output)
	return err
}

func runTrialExport(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("trial export", flag.ContinueOnError)
	flags.SetOutput(stderr)
	output := flags.String("output", "", "new report path")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 1 || *output == "" {
		return errors.New("trial export requires one trial id and --output FILE")
	}
	_, controller, err := openTrialCLI(ctx)
	if err != nil {
		return err
	}
	defer controller.Close()
	raw, err := controller.Export(ctx, flags.Arg(0))
	if err != nil {
		return err
	}
	if len(raw) == 0 || raw[len(raw)-1] != '\n' {
		raw = append(raw, '\n')
	}
	if err := writeExclusiveFile(*output, raw); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "Exported sealed trial %s to %s.\n", flags.Arg(0), *output)
	return err
}

func runTrialBackup(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("trial backup", flag.ContinueOnError)
	flags.SetOutput(stderr)
	output := flags.String("output", "", "new verified trial ledger snapshot")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *output == "" {
		return errors.New("trial backup requires --output FILE")
	}
	_, controller, err := openTrialCLI(ctx)
	if err != nil {
		return err
	}
	defer controller.Close()
	if err := controller.Backup(ctx, *output); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "Created and verified trial ledger backup at %s.\n", *output)
	return err
}

func runTrialRestore(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("trial restore", flag.ContinueOnError)
	flags.SetOutput(stderr)
	input := flags.String("input", "", "verified trial ledger snapshot")
	stateDir := flags.String("state-dir", "", "state directory without an existing trials.db")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *input == "" || *stateDir == "" {
		return errors.New("trial restore requires --input FILE and --state-dir DIR")
	}
	cfg, err := config.Load(*stateDir)
	if err != nil {
		return err
	}
	if err := requireAuditKey(cfg); err != nil {
		return err
	}
	target, err := trial.RestoreController(ctx, *input, cfg.StateDir, []byte(cfg.AuditKey))
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "Restored and verified trial ledger at %s.\n", target)
	return err
}

func runTrialAbort(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("trial abort", flag.ContinueOnError)
	flags.SetOutput(stderr)
	reason := flags.String("reason", "", "operator-visible abort reason")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 1 || *reason == "" {
		return errors.New("trial abort requires one trial id and --reason")
	}
	_, controller, err := openTrialCLI(ctx)
	if err != nil {
		return err
	}
	defer controller.Close()
	if err := controller.Abort(ctx, flags.Arg(0), *reason); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "Aborted trial %s.\n", flags.Arg(0))
	return err
}

func openTrialCLI(ctx context.Context) (config.Config, *trial.Controller, error) {
	cfg, err := config.Load("")
	if err != nil {
		return config.Config{}, nil, err
	}
	if err := requireAuditKey(cfg); err != nil {
		return config.Config{}, nil, err
	}
	controller, err := trial.OpenController(ctx, filepath.Join(cfg.StateDir, "trials.db"), []byte(cfg.AuditKey))
	if err != nil {
		return config.Config{}, nil, err
	}
	return cfg, controller, nil
}

func writeIndentedJSON(writer io.Writer, value any) error {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	_, err = writer.Write(raw)
	return err
}

// The trial service is optional and shares only the site's control storage.
// The site lease excludes concurrent snapshots and offline maintenance.
func serveSiteTrial(ctx context.Context, dir string) error {
	root, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	release, err := holdSiteAccess(root, "")
	if err != nil {
		return err
	}
	defer release()
	site, err := readLocalSite(root)
	if err != nil {
		return err
	}
	cfg, err := site.roleConfig(root, "control")
	if err != nil {
		return err
	}
	if cfg.TrialTLSCert != "" || cfg.TrialTLSKey != "" || cfg.TrialPort == site.Control || cfg.TrialPort == site.HTTP || cfg.TrialPort == site.SSH {
		return errors.New("local trials need a distinct loopback port and no trial TLS overrides")
	}
	return serveTrial(ctx, cfg, "127.0.0.1:"+strconv.Itoa(cfg.TrialPort))
}

func serveTrial(ctx context.Context, cfg config.Config, address string) error {
	if err := requireAuditKey(cfg); err != nil {
		return err
	}
	controller, err := trial.OpenController(ctx, filepath.Join(cfg.StateDir, "trials.db"), []byte(cfg.AuditKey))
	if err != nil {
		return err
	}
	defer controller.Close()
	serverConfig := httpserver.Defaults(address)
	serverConfig.TLSCert = cfg.TrialTLSCert
	serverConfig.TLSKey = cfg.TrialTLSKey
	slog.Info("trial_started", "component", "trial", "address", address)
	err = httpserver.Run(ctx, serverConfig, trial.NewHandler(controller))
	if err != nil {
		return err
	}
	slog.Info("trial_stopped", "component", "trial")
	return nil
}

func requireAuditKey(cfg config.Config) error {
	if len(cfg.AuditKey) < 32 {
		return errors.New("TRAP_AUDIT_KEY is missing or shorter than 32 characters")
	}
	return nil
}
