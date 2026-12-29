package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/defensereview"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

var errBuildGate = errors.New("offline defense regression gate failed")

// The digest comes from the build configuration, separately from downloaded
// files. Changes to the expected list or its threshold therefore fail closed.
func runDefenseCheck(ctx context.Context, args []string, out, stderr io.Writer) error {
	f := flag.NewFlagSet("defense-review check", flag.ContinueOnError)
	f.SetOutput(stderr)
	path := f.String("manifest", "", "frozen manifest next to downloaded case and regression files")
	digest := f.String("manifest-sha256", "", "trusted SHA-256 of manifest bytes")
	keyPath := f.String("case-public", "", "trusted case verification key")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if !trialprotocol.ValidSHA256(*digest) || f.NArg() != 0 || *path == "" || *keyPath == "" {
		return errBuildGate
	}
	file, err := os.Open(*path)
	if err != nil {
		return err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, 32<<10+1))
	if err != nil {
		return err
	}
	var plan defensereview.BuildPlan
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if len(raw) > 32<<10 || trialprotocol.HashHex(raw) != *digest || canonical.ValidateUniqueJSONKeys(raw) != nil || dec.Decode(&plan) != nil || dec.Decode(new(any)) != io.EOF || !plan.Valid() {
		return errBuildGate
	}
	key, err := casework.ReadKey(*keyPath, ed25519.PublicKeySize)
	if err != nil {
		return err
	}
	var blocked, changed int
	checks := make([]defensereview.BuildCheck, len(plan.Entries))
	for i, e := range plan.Entries {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		checks[i] = checkDefenseFiles(ctx, filepath.Dir(*path), e, ed25519.PublicKey(key))
		switch checks[i].Status {
		case "unchanged":
		case "changed":
			changed++
		default:
			blocked++
		}
	}
	pass := blocked == 0 && changed <= plan.MaxChanged
	if err := json.NewEncoder(out).Encode(map[string]any{"scope": "offline_frozen_source", "live_source_checked": false, "version": control.Version, "manifest_sha256": *digest, "items": checks, "max_changed": plan.MaxChanged, "blocked": blocked, "changed": changed, "pass": pass}); err != nil {
		return err
	}
	if !pass {
		return errBuildGate
	}
	return nil
}

func checkDefenseFiles(ctx context.Context, dir string, e defensereview.BuildEntry, key ed25519.PublicKey) defensereview.BuildCheck {
	c := defensereview.BuildCheck{ID: e.ID, Input: e.Input, Expected: e.Expected, Status: "invalid"}
	var r defensereview.Regression
	if err := readDefenseInput(filepath.Join(dir, "sahara-regression-"+e.ID+".json"), &r); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			c.Status = "missing"
		}
		return c
	}
	if r.CheckSignature(key) != nil {
		return c
	}
	if !e.Matches(r) {
		c.Status = "outdated"
		return c
	}
	file, err := os.Open(filepath.Join(dir, "sahara-case-"+e.ID+".json"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			c.Status = "missing"
		}
		return c
	}
	defer file.Close()
	b, err := casework.Verify(file, key)
	if err != nil {
		return c
	}
	check, err := r.CheckBuild(ctx, b, key)
	if err != nil {
		return c
	}
	// Offline automation requires a trusted expected result, even if the
	// same input was subsequently replayed and signed again at the site.
	if e.Expected == "" && (check.Status == "unchanged" || check.Status == "changed") {
		c.Status = "unreviewed"
		return c
	}
	return check
}
