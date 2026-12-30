package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"

	"github.com/Coff0xc/sahara/internal/regional"
)

const regionalReviewUsage = "regional-review init|verify --config ABS_JSON [--expect-head SHA256 for verify]"

func runRegionalReview(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] != "init" && args[0] != "verify" {
		return errors.New(regionalReviewUsage)
	}
	flags := flag.NewFlagSet("regional-review", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	path := flags.String("config", "", "private regional review authority configuration")
	expected := flags.String("expect-head", "", "independently retained checkpoint head")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 || !filepath.IsAbs(*path) || (*expected != "" && (args[0] == "init" || len(*expected) != 64)) {
		return errors.New(regionalReviewUsage)
	}
	config, err := regional.LoadReviewConfig(*path)
	if err != nil {
		return err
	}
	key := []byte(os.Getenv("TRAP_AUDIT_KEY"))
	var checkpoint regional.ReviewCheckpoint
	if args[0] == "init" {
		authority, err := regional.OpenReviewAuthority(ctx, config, key, true)
		if err != nil {
			return err
		}
		defer authority.Close()
		checkpoint, err = authority.Checkpoint(ctx)
		if err != nil {
			return err
		}
	} else {
		checkpoint, err = regional.VerifyReviewAuthority(ctx, config, key, *expected)
		if err != nil {
			return err
		}
	}
	return json.NewEncoder(stdout).Encode(checkpoint)
}
