// Command score joins separately generated predictions to the versioned
// evaluation corpus and writes a JSON metrics report to stdout.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/Coff0xc/sahara/internal/evalcorpus"
	"github.com/Coff0xc/sahara/internal/evalscore"
)

func main() {
	corpusDir := flag.String("corpus", "eval/corpus/v1", "versioned corpus directory")
	predictionPath := flag.String("predictions", "", "NDJSON predictions file (required)")
	minimum := flag.Int("min-class-support", evalscore.DefaultMinimumClassSupport, "minimum non-synthetic gold samples required in every class")
	flag.Parse()
	if *predictionPath == "" || flag.NArg() != 0 {
		fatal("usage: go run ./eval/score --predictions FILE [--corpus DIR] [--min-class-support N]")
	}
	if *minimum < evalscore.DefaultMinimumClassSupport {
		fatal(fmt.Sprintf("--min-class-support cannot be lower than the default floor of %d", evalscore.DefaultMinimumClassSupport))
	}
	manifest, samples, err := evalcorpus.Load(*corpusDir)
	if err != nil {
		fatal(fmt.Sprintf("load corpus: %v", err))
	}
	file, err := os.Open(*predictionPath)
	if err != nil {
		fatal(fmt.Sprintf("open predictions: %v", err))
	}
	predictions, readErr := evalscore.ReadPredictions(file)
	closeErr := file.Close()
	if readErr != nil {
		fatal(readErr.Error())
	}
	if closeErr != nil {
		fatal(fmt.Sprintf("close predictions: %v", closeErr))
	}
	report, err := evalscore.Evaluate(manifest, samples, predictions, evalscore.Options{
		MinimumClassSupport: *minimum, GeneratedAt: time.Now().UTC(),
	})
	if err != nil {
		fatal(fmt.Sprintf("evaluate predictions: %v", err))
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(report); err != nil {
		fatal(fmt.Sprintf("write report: %v", err))
	}
}

func fatal(message string) {
	fmt.Fprintln(os.Stderr, message)
	os.Exit(2)
}
