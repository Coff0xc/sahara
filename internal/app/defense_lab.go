package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/defenselab"
)

func runDefenseLab(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || !slices.Contains([]string{"history", "compare"}, args[0]) {
		return errors.New("usage: sahara defense-lab history|compare --input FILE")
	}
	if args[0] == "history" {
		return runDefenseHistory(args[1:], stdout, stderr)
	}
	flags := flag.NewFlagSet("defense-lab compare", flag.ContinueOnError)
	flags.SetOutput(stderr)
	path := flags.String("input", "", "approved synthetic comparison JSON")
	historyPath := flags.String("history", "", "paired observations for the same world and checkpoint")
	require := flags.String("require", "", "fail if this policy exceeds the registered budget or cannot be compared")
	scratch := flags.String("scratch", "", "optional directory for disposable SQLite copies")
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *path == "" || flags.NArg() != 0 {
		return errors.New("defense-lab compare requires --input FILE")
	}
	if *require != "" && !slices.Contains([]string{"original", "access-control", "terminal-isolation", "agent-permissions"}, *require) {
		return errors.New("unknown defense lab policy")
	}
	var input defenselab.CaseInput
	if err := readDefenseInput(*path, &input); err != nil {
		return err
	}
	var history *defenselab.HistoryReport
	if *historyPath != "" {
		var observations defenselab.HistoryInput
		if err := readDefenseInput(*historyPath, &observations); err != nil {
			return err
		}
		projected, err := defenselab.ReplayHistory(observations)
		if err != nil {
			return err
		}
		if err := defenselab.VerifyCheckpoint(input, projected); err != nil {
			return err
		}
		history = &projected
	}
	report, err := defenselab.Compare(ctx, input, *scratch)
	if err != nil {
		return err
	}
	report.History = history
	if history != nil && (len(history.Missing) != 0 || len(history.AsKnown.Uncertain) != 0 || len(history.Corrected.Uncertain) != 0) {
		report.Comparable = false
		report.Reasons = append(report.Reasons, "linked_history_incomplete")
	}
	if err := json.NewEncoder(stdout).Encode(report); err != nil {
		return err
	}
	if *require == "" {
		return nil
	}
	for _, candidate := range report.Branches {
		if candidate.Policy == *require && candidate.BudgetPass && report.Comparable {
			return nil
		}
	}
	return fmt.Errorf("%s did not meet the defense experiment gate", *require)
}

func runDefenseHistory(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("defense-lab history", flag.ContinueOnError)
	flags.SetOutput(stderr)
	path := flags.String("input", "", "authorized redacted historical observations JSON")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *path == "" || flags.NArg() != 0 {
		return errors.New("defense-lab history requires --input FILE")
	}
	var input defenselab.HistoryInput
	if err := readDefenseInput(*path, &input); err != nil {
		return err
	}
	report, err := defenselab.ReplayHistory(input)
	if err != nil {
		return err
	}
	return json.NewEncoder(stdout).Encode(report)
}

func readDefenseInput(path string, target any) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	const limit = 24 << 20
	raw, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return err
	}
	if len(raw) > limit || canonical.ValidateUniqueJSONKeys(raw) != nil {
		return errors.New("invalid defense lab input")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return errors.New("defense lab input does not match its schema")
	}
	return nil
}
