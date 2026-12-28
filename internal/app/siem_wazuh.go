package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"path/filepath"
	"time"

	"github.com/Coff0xc/sahara/internal/siemexport"
)

func runWazuh(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	ro := args[0] == "wazuh-status"
	var c siemexport.WazuhConfig
	var every time.Duration
	fs := flag.NewFlagSet("siem "+args[0], flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	site := fs.String("site", "", "existing setup site")
	fs.StringVar(&c.State, "state-dir", "", "existing control state directory")
	fs.StringVar(&c.Directory, "directory", "", "existing private SIEM ECS segment directory")
	fs.StringVar(&c.Output, "output", "", "separate, private Wazuh output directory outside the site")
	if !ro {
		fs.StringVar(&c.Previous, "continue-from", "", "verified prior Wazuh directory, only when rotating into a separate new target")
		fs.Int64Var(&c.RotateBytes, "rotate-bytes", 1<<20, "maximum size of a new immutable JSONL file (4096..8388608)")
		fs.Int64Var(&c.MaxBytes, "max-bytes", 128<<20, "total published file byte limit")
		fs.IntVar(&c.MaxFiles, "max-files", 128, "total file limit (1..200)")
		fs.Int64Var(&c.MinFreeBytes, "min-free-bytes", 64<<20, "free byte reserve (minimum 1048576)")
		fs.DurationVar(&every, "interval", 0, "repeat in foreground after 5s..1h, zero for one batch")
	}
	err := fs.Parse(args[1:])
	if errors.Is(err, flag.ErrHelp) {
		fs.SetOutput(stderr)
		fs.PrintDefaults()
		return nil
	}
	if err != nil || fs.NArg() != 0 || !uniqueSIEMOptions(fs, args[1:]) || (*site == "") == (c.State == "") || c.Directory == "" || c.Output == "" || every != 0 && (every < 5*time.Second || every > time.Hour) {
		return errors.New("invalid siem wazuh options")
	}
	if *site != "" {
		if _, err := readLocalSite(*site); err != nil {
			return err
		}
		c.State = filepath.Join(*site, "control")
	}
	out := json.NewEncoder(stdout)
	for {
		if err := ctx.Err(); err != nil {
			if errors.Is(err, context.Canceled) {
				return nil
			}
			return err
		}
		release, err := holdSiteAccess(*site, c.State)
		if err != nil {
			return err
		}
		if outsideControl(c.State, c.Output) != nil || outsideControl(c.State, c.Directory) != nil ||
			c.Previous != "" && (outsideControl(c.State, c.Previous) != nil || outsideControl(c.Previous, c.Output) != nil) {
			release()
			return errControlOutput
		}
		report, err := siemexport.Wazuh(ctx, c, ro)
		release()
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if e := out.Encode(report); e != nil {
			return e
		}
		if err != nil || every == 0 {
			return err
		}
		c.Previous = ""
		timer := time.NewTimer(every)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
}
