package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"

	"github.com/Coff0xc/sahara/internal/defenselab"
)

func runDefenseWorkspace(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	const usage = "usage: sahara defense-lab workspace init|status|resume|pause|step|clone|rollback|delete"
	if len(args) == 0 {
		return errors.New(usage)
	}
	action := args[0]
	if action == "-h" || action == "--help" {
		_, err := io.WriteString(stdout, usage+"\n")
		return err
	}
	flags := flag.NewFlagSet("defense-lab workspace "+action, flag.ContinueOnError)
	flags.SetOutput(stderr)
	path := flags.String("db", "", "private experiment workspace database")
	var inputPath, historyPath string
	request := defenselab.BranchChange{Action: action}
	switch action {
	case "init":
		flags.StringVar(&inputPath, "input", "", "approved synthetic comparison JSON")
		flags.StringVar(&historyPath, "history", "", "paired history for the same world and checkpoint")
	case "status":
		flags.StringVar(&request.Name, "branch", "", "branch to inspect, or omit to list")
	case "resume", "pause", "step", "clone", "rollback", "delete":
		flags.StringVar(&request.Name, "branch", "", "branch to change")
		flags.IntVar(&request.ExpectedGeneration, "expect", 0, "expected generation from status")
		if action == "step" {
			flags.IntVar(&request.Steps, "count", 1, "maximum number of operations in this batch")
		}
		if action == "clone" {
			flags.StringVar(&request.NewName, "as", "", "name of the isolated copy")
		}
	default:
		return errors.New(usage)
	}
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *path == "" || flags.NArg() != 0 {
		return errors.New("workspace requires --db FILE and accepts options only")
	}
	if action == "init" {
		var input defenselab.CaseInput
		if inputPath == "" {
			return errors.New("workspace init requires --input FILE")
		}
		if err := readDefenseInput(inputPath, &input); err != nil {
			return err
		}
		history, err := readLinkedHistory(historyPath, input)
		if err != nil {
			return err
		}
		if err := defenselab.CreateWorkspace(ctx, *path, input, history); err != nil {
			return err
		}
	}
	workspace, err := defenselab.OpenWorkspace(ctx, *path)
	if err != nil {
		return err
	}
	defer workspace.Close()
	if action == "init" || action == "status" {
		report, err := workspace.Observe(ctx, request.Name)
		if err != nil {
			return err
		}
		return json.NewEncoder(stdout).Encode(report)
	}
	result, err := workspace.Change(ctx, request)
	if err != nil {
		return err
	}
	return json.NewEncoder(stdout).Encode(result)
}
