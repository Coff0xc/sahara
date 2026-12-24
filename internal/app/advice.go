package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"time"

	"github.com/Coff0xc/sahara/internal/llm"
)

func runAdvice(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("advise", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var cfg llm.AdviceConfig
	path := flags.String("input", "", "operator-approved input JSON file")
	flags.StringVar(&cfg.Endpoint, "endpoint", "", "optional loopback chat completions URL")
	flags.StringVar(&cfg.Model, "model", "", "optional model identifier")
	flags.DurationVar(&cfg.Timeout, "timeout", 5*time.Second, "maximum model request duration")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *path == "" || flags.NArg() != 0 {
		return errors.New("advise requires --input FILE")
	}
	file, err := os.Open(*path)
	if err != nil {
		return err
	}
	defer file.Close()
	input, err := llm.ParseAdviceInput(file)
	if err != nil {
		return err
	}
	result, err := llm.Advise(ctx, input, cfg)
	if err != nil {
		return err
	}
	return json.NewEncoder(stdout).Encode(result)
}
