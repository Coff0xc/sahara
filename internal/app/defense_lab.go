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
	if len(args) == 0 || !slices.Contains([]string{"history", "compare", "workspace"}, args[0]) {
		return errors.New("usage: sahara defense-lab history|compare|workspace")
	}
	switch args[0] {
	case "history":
		return runDefenseHistory(args[1:], stdout, stderr)
	case "workspace":
		return runDefenseWorkspace(ctx, args[1:], stdout, stderr)
	}
	flags := flag.NewFlagSet("defense-lab compare", flag.ContinueOnError)
	flags.SetOutput(stderr)
	path := flags.String("input", "", "approved synthetic comparison JSON")
	var sources defenseHistoryFlags
	sources.bind(flags, "history")
	require := flags.String("require", "", "fail if this policy exceeds the registered budget or cannot be compared")
	gain := flags.String("require-gain", "", "require avoided forbidden effects and a passing budget for this policy")
	explain := flags.Bool("explain", false, "include policy differences, downstream dependencies and affected normal tasks")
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
	if *require != "" && *gain != "" {
		return errors.New("choose either --require or --require-gain")
	}
	policy := *require
	if *gain != "" {
		policy = *gain
	}
	if policy != "" && !slices.Contains([]string{"original", "access-control", "terminal-isolation", "agent-permissions"}, policy) {
		return errors.New("unknown defense lab policy")
	}
	var input defenselab.CaseInput
	if err := readDefenseInput(*path, &input); err != nil {
		return err
	}
	history, err := sources.project()
	if err != nil {
		return err
	}
	report, err := defenselab.CompareWithHistory(ctx, input, history, *scratch)
	if err != nil {
		return err
	}
	var output any = report
	if *explain {
		var changes []defenselab.Explanation
		if report.Comparable {
			for _, branch := range report.Branches[1:] {
				changes = append(changes, defenselab.Explain(input, branch.Policy, report.Branches[0].Receipts, branch.Receipts))
			}
		}
		output = struct {
			defenselab.Comparison
			Explanations []defenselab.Explanation `json:"explanations"`
		}{report, changes}
	}
	if err := json.NewEncoder(stdout).Encode(output); err != nil {
		return err
	}
	if policy == "" {
		return nil
	}
	for _, candidate := range report.Branches {
		if candidate.Policy == policy && candidate.BudgetPass && report.Comparable &&
			(*gain == "" || candidate.AvoidedForbiddenEffects > 0) {
			return nil
		}
	}
	return fmt.Errorf("%s did not meet the defense experiment gate", policy)
}

func readLinkedHistory(path string) (*defenselab.HistoryReport, error) {
	if path == "" {
		return nil, nil
	}
	var observations defenselab.HistoryInput
	if err := readDefenseInput(path, &observations); err != nil {
		return nil, err
	}
	projected, err := defenselab.ReplayHistory(observations)
	if err != nil {
		return nil, err
	}
	return &projected, nil
}

func runDefenseHistory(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("defense-lab history", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var sources defenseHistoryFlags
	sources.bind(flags, "input")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("defense-lab history accepts options only")
	}
	report, err := sources.project()
	if err != nil {
		return err
	}
	if report == nil {
		return errors.New("defense-lab history requires --input or a signed case")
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
