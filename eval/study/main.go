// Command study builds neutral study briefings and inventories observations.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/Coff0xc/sahara/internal/study"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, stdout io.Writer) error {
	const usage = "expected plan, packet, inventory, score, cutover, product-compare, association, normal-catalog, benchmark-catalog, benchmark-attempts, engagement-score, task-replay, purchase-live, maintenance-live, booking-live, training-live, print-live, analyst-packet, analyst-score, agreement-freeze, agreement-score, attribution-freeze or attribution-score"
	if len(args) == 0 {
		return errors.New(usage)
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	out := json.NewEncoder(stdout)
	out.SetIndent("", "  ")
	if args[0] == "plan" {
		build := flags.String("build", "", "full commit ID")
		template := flags.String("scenario", "", "synthetic scenario ID")
		environment := flags.String("environment", "", "isolated environment ID")
		seed := flags.Int64("seed", 0, "registered data seed")
		if err := parseFlags(flags, args[1:]); err != nil {
			return err
		}
		plan, err := study.NewPlan(*build, *template, *environment, *seed)
		if err != nil {
			return err
		}
		return out.Encode(plan)
	}
	switch args[0] {
	case "product-compare":
		return runProductComparison(flags, args[1:], out)
	case "association":
		return runAssociation(flags, args[1:], out)
	case "attribution-freeze", "attribution-score":
		return runAttribution(flags, args[1:], out)
	case "agreement-freeze", "agreement-score":
		return runAgreement(flags, args[1:], out)
	case "analyst-packet", "analyst-score":
		return runAnalyst(flags, args, stdout)
	case "score":
		return runScore(flags, args[1:], out)
	case "cutover":
		return runCutover(flags, args[1:], out)
	case "benchmark-catalog":
		return runBenchmarkCatalog(flags, args[1:], out)
	case "normal-catalog":
		return exportNormalCatalog(flags, args[1:], out)
	case "benchmark-attempts":
		return runBenchmarkAttempts(flags, args[1:], out)
	case "engagement-score":
		return runEngagementScore(flags, args[1:], out)
	case "task-replay":
		return runTaskReplay(flags, args[1:], out)
	case "purchase-live":
		return runPurchaseLive(flags, args[1:], out)
	case "maintenance-live":
		return runMaintenanceLive(flags, args[1:], out)
	case "booking-live":
		return runBookingLive(flags, args[1:], out)
	case "training-live":
		return runTrainingLive(flags, args[1:], out)
	case "print-live":
		return runPrintLive(flags, args[1:], out)
	}
	planFile := flags.String("plan", "", "operator-only preregistration")
	switch args[0] {
	case "packet":
		cell := flags.String("cell", "", "assigned cell")
		session := flags.String("session", "", "random opaque participant session")
		entry := flags.String("entry", "", "one local starting point")
		if err := parseFlags(flags, args[1:]); err != nil {
			return err
		}
		plan, err := readPlan(*planFile)
		if err != nil {
			return err
		}
		packet, err := plan.ParticipantPacket(*cell, *session, *entry)
		if err != nil {
			return err
		}
		return out.Encode(packet)
	case "inventory":
		input := flags.String("observations", "", "de-identified observation NDJSON")
		if err := parseFlags(flags, args[1:]); err != nil {
			return err
		}
		plan, err := readPlan(*planFile)
		if err != nil {
			return err
		}
		rows, err := readRows[study.Observation](*input)
		if err != nil {
			return err
		}
		result, err := study.InventoryFor(plan, rows)
		if err != nil {
			return err
		}
		digest, _ := plan.Digest()
		return out.Encode(map[string]any{"plan_digest": digest, "cells": result})
	default:
		return errors.New(usage)
	}
}

func parseFlags(flags *flag.FlagSet, args []string) error {
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	return nil
}

func readPlan(filename string) (study.Plan, error) {
	file, err := os.Open(filename)
	if err != nil {
		return study.Plan{}, err
	}
	defer file.Close()
	return study.ReadJSON[study.Plan](file, 1<<20)
}

func readRows[T any](filename string) ([]T, error) {
	file, err := os.Open(filename)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return study.ReadRows[T](file)
}
