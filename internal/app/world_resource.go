package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/Coff0xc/sahara/internal/study"
)

const worldResourceUsage = "world resource list | verify --id RESOURCE --sha256 DIGEST | backup or restore --id RESOURCE --state-dir DIR --artifact FILE --credential PRIVATE_JSON | runtime init|preview|apply|status|history|run"

func runWorldResource(ctx context.Context, args []string, stdout io.Writer) error {
	output := json.NewEncoder(stdout)
	output.SetIndent("", "  ")
	if len(args) == 1 && args[0] == "list" {
		return output.Encode(study.LocalBusinessResources())
	}
	if len(args) > 0 && (args[0] == "backup" || args[0] == "restore") {
		return runWorldBackup(ctx, args, stdout)
	}
	if len(args) > 0 && args[0] == "runtime" {
		return runWorldRuntime(ctx, args[1:], stdout)
	}
	if len(args) == 0 || args[0] != "verify" {
		return errors.New(worldResourceUsage)
	}
	flags := flag.NewFlagSet("world resource verify", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	id := flags.String("id", "", "registered local resource ID")
	digest := flags.String("sha256", "", "independently pinned SHA-256 of this Sahara executable")
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, err = fmt.Fprintln(stdout, worldResourceUsage)
			return err
		}
		return errors.New(worldResourceUsage)
	}
	if flags.NArg() != 0 || *id == "" || *digest == "" {
		return errors.New(worldResourceUsage)
	}
	executable, err := os.Executable()
	if err != nil {
		return errors.New("could not identify local resource verification executable")
	}
	result, err := study.VerifyLocalBusinessResource(ctx, *id, executable, *digest)
	if result.Version == 0 {
		return err
	}
	return errors.Join(err, output.Encode(result))
}
