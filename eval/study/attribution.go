package main

import (
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"

	"github.com/Coff0xc/sahara/internal/study"
)

func runAttribution(flags *flag.FlagSet, args []string, out *json.Encoder) error {
	flags.SetOutput(io.Discard)
	options := []string{"plan", "frame"}
	score := flags.Name() == "attribution-score"
	if score {
		options = append(options, "sha256", "predictions")
	}
	invalid := errors.New("expected distinct bounded local attribution files and unique flags, see eval/study/attribution.md")
	values := map[string]string{}
	for _, name := range options {
		flags.Func(name, "registered offline attribution material", func(v string) error {
			if v == "" || values[name] != "" {
				return invalid
			}
			values[name] = v
			return nil
		})
	}
	if err := parseFlags(flags, args); err != nil || len(values) != len(options) {
		return invalid
	}
	file, pinfo, err := agreementFile(values["plan"], ".json", 1<<20)
	if err != nil {
		return invalid
	}
	defer file.Close()
	plan, err := study.ReadAttributionPlan(file)
	if err != nil {
		return err
	}
	frame, finfo, err := agreementFile(values["frame"], ".json", study.MaxAttributionBytes)
	if err != nil {
		return invalid
	}
	defer frame.Close()
	if os.SameFile(pinfo, finfo) {
		return invalid
	}
	experiment, err := study.FreezeAttribution(plan, frame)
	if err != nil {
		return err
	}
	if !score {
		return out.Encode(experiment.Packet())
	}
	predictions, info, err := agreementFile(values["predictions"], ".jsonl", study.MaxAttributionBytes)
	if err != nil {
		return invalid
	}
	defer predictions.Close()
	if os.SameFile(pinfo, info) || os.SameFile(finfo, info) {
		return invalid
	}
	report, err := experiment.ScoreAttribution(values["sha256"], predictions)
	if err != nil {
		return err
	}
	return out.Encode(report)
}
