package main

import (
	"encoding/json"
	"errors"
	"flag"
	"os"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/study"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

// Independent reviewers supply one decision per business contract. No
// generated fixture, test result or renamed variant is a review.
type catalogDecision struct {
	Task      string `json:"task_id"`
	Source    string `json:"source_sha256"`
	Reviewer  string `json:"reviewer"`
	Reference string `json:"review_reference"`
	Decision  string `json:"decision"`
}

func exportNormalCatalog(flags *flag.FlagSet, args []string, out *json.Encoder) error {
	path := flags.String("out-dir", "", "new directory for catalog, plan and content-addressed proofs")
	reviews := flags.String("reviews", "", "optional de-identified reviewer NDJSON")
	revision := flags.String("revision", study.NormalTaskCatalogRevision, "fixed catalog revision")
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	catalog, plan, files, err := study.NormalTaskPackage(*revision)
	if err != nil {
		return err
	}
	if *reviews != "" {
		rows, err := readRows[catalogDecision](*reviews)
		if err != nil {
			return err
		}
		targets := map[string]*study.BenchmarkTask{}
		for i, task := range catalog.Tasks {
			targets[task.ID] = &catalog.Tasks[i]
		}
		for _, review := range rows {
			task := targets[review.Task]
			if task == nil || task.Provenance.SourceSHA256 != review.Source || !study.ValidReference(review.Reviewer) ||
				!study.ValidReference(review.Reference) || (review.Decision != "approved" && review.Decision != "disputed" && review.Decision != "unknown") {
				return errors.New("invalid, duplicate or unbound business review")
			}
			delete(targets, review.Task)
			data, err := canonical.Marshal(review)
			if err != nil {
				return err
			}
			digest := trialprotocol.HashHex(data)
			files[digest] = data
			if review.Decision == "approved" {
				task.Provenance.ReviewSHA256 = digest
			}
		}
		data, err := canonical.Marshal(rows)
		if err != nil {
			return err
		}
		files["reviews.json"] = data
	}
	verify := func(id string) (bool, error) { return files[id] != nil, nil }
	inventory, err := study.AuditBenchmarkCatalog(catalog, verify)
	if err != nil {
		return err
	}
	// An approved review changes the catalog digest and must also produce
	// a fresh offline plan. Never reassign already collected trial evidence.
	plan.CatalogSHA256 = inventory.CatalogSHA256
	grid, err := study.AuditNormalAttempts(catalog, plan, nil, verify)
	if err != nil {
		return err
	}
	for name, value := range map[string]any{"catalog.json": catalog, "plan.json": plan, "inventory.json": inventory, "grid.json": grid} {
		files[name], err = canonical.Marshal(value)
		if err != nil {
			return err
		}
	}
	if err = os.Mkdir(*path, 0700); err != nil {
		return err
	}
	root, err := os.OpenRoot(*path)
	if err != nil {
		return err
	}
	defer root.Close()
	for name, data := range files {
		f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, writeErr := f.Write(data)
		if err = errors.Join(writeErr, f.Close()); err != nil {
			return err
		}
	}
	return out.Encode(map[string]any{"catalog_revision": *revision, "inventory": inventory, "plan_sha256": grid.PlanSHA256, "scope": "synthetic_tasks_with_operator_declared_reviews"})
}
