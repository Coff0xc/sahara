package app

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"path/filepath"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/serviceaccount"
)

func controlConfig(site, state string) (config.Config, error) {
	if site == "" {
		return config.Load(state)
	}
	if state != "" {
		return config.Config{}, errors.New("choose --site or --state-dir")
	}
	profile, err := readLocalSite(site)
	if err != nil {
		return config.Config{}, err
	}
	return profile.roleConfig(site, "control")
}

func runServiceAccount(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("service-account requires issue, list or revoke")
	}
	op := args[0]
	fs := flag.NewFlagSet("service-account "+op, flag.ContinueOnError)
	fs.SetOutput(stderr)
	site := fs.String("site", "", "site created by setup")
	state := fs.String("state-dir", "", "existing control state directory")
	var id, role, output string
	var ttl time.Duration
	if op == "issue" || op == "revoke" {
		fs.StringVar(&id, "id", "", "unique integration name")
	}
	if op == "issue" {
		fs.StringVar(&role, "role", "", "monitor or siem")
		fs.StringVar(&output, "output", "", "new private client token file")
		fs.DurationVar(&ttl, "ttl", 30*24*time.Hour, "token lifetime (1m..8760h)")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 || (op != "issue" && op != "revoke" && op != "list") {
		return errors.New("service-account requires issue, list or revoke with named options")
	}
	release, err := holdSiteAccess(*site, *state)
	if err != nil {
		return err
	}
	defer release()
	cfg, err := controlConfig(*site, *state)
	if err != nil {
		return err
	}
	if *site == "" {
		releaseProfile, err := controlProfileLease(cfg.StateDir, false)
		if err != nil {
			return err
		}
		defer releaseProfile()
	}
	if err := cfg.RequireSecrets("control"); err != nil {
		return err
	}
	if _, err := privatefile.StatRegular(filepath.Join(cfg.StateDir, "control.db")); err != nil {
		return errors.New("an existing private control database is required")
	}
	if err := checkLocalControlSchema(ctx, cfg.StateDir); err != nil {
		return err
	}
	registry := serviceaccount.Registry{StateDir: cfg.StateDir, AuditKey: cfg.AuditKey}
	var result any
	now := time.Now()
	switch op {
	case "issue":
		output, err = prepareAccountOutput(cfg.StateDir, output, false)
		if err != nil {
			return err
		}
		result, err = registry.Issue(id, role, output, ttl, now)
	case "list":
		result, err = registry.List(now)
	case "revoke":
		result, err = registry.Revoke(id, now)
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(stdout).Encode(result)
}
