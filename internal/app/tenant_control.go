package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/storage"
)

type controlTenantManifest struct {
	Version int                 `json:"version"`
	Tenants []controlTenantSpec `json:"tenants"`
}

type controlTenantSpec struct {
	Host     string `json:"host"`
	StateDir string `json:"state_directory"`
	Binding  string `json:"enterprise_site"`
}

func readControlTenantManifest(path string) ([]control.TenantConfig, error) {
	f, err := storage.OpenPrivate(path)
	if err != nil {
		return nil, control.ErrTenantCenter
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 || canonical.ValidateUniqueJSONKeys(raw) != nil {
		return nil, control.ErrTenantCenter
	}
	var manifest controlTenantManifest
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&manifest) != nil || decoder.Decode(new(any)) != io.EOF || manifest.Version != 1 {
		return nil, control.ErrTenantCenter
	}
	configs := make([]control.TenantConfig, 0, len(manifest.Tenants))
	for _, entry := range manifest.Tenants {
		if !filepath.IsAbs(entry.StateDir) || entry.Binding == "" {
			return nil, control.ErrTenantCenter
		}
		dir, err := storage.CanonicalDirectory(entry.StateDir)
		if err != nil {
			return nil, control.ErrTenantCenter
		}
		profile, err := storage.OpenPrivate(filepath.Join(dir, ".env"))
		if err != nil || profile.Close() != nil {
			return nil, control.ErrTenantCenter
		}
		cfg, err := config.LoadDirectory(dir)
		if err != nil || cfg.EnterpriseSite != entry.Binding {
			return nil, control.ErrTenantCenter
		}
		// A relative tenant profile path belongs to that profile's private
		// directory, never to the shared process working directory.
		for _, setting := range []*string{&cfg.ControlTLSCert, &cfg.ControlTLSKey, &cfg.CaseSigningKeyFile,
			&cfg.OperatorOIDCFile, &cfg.EnterprisePolicyFile, &cfg.EnterpriseOverviewDir, &cfg.NotificationMailFile,
			&cfg.NotificationHandoffFile, &cfg.GeoIPCountryDB, &cfg.GeoIPASNDB, &cfg.SourceIndicatorsFile,
			&cfg.ScenarioBundle, &cfg.StatusTemplateFile} {
			if *setting != "" && !filepath.IsAbs(*setting) {
				*setting = filepath.Join(dir, *setting)
			}
		}
		configs = append(configs, control.TenantConfig{Host: entry.Host, Config: cfg})
	}
	return configs, control.ValidateTenantConfigs(configs)
}

func serveTenantCenter(ctx context.Context, manifest, address string) (result error) {
	configs, err := readControlTenantManifest(manifest)
	if err != nil {
		return err
	}
	// Preserve the existing per-state writer and maintenance lease rules.
	// Acquire every named source before opening any tenant control database.
	var releases []func()
	defer func() {
		for i := len(releases) - 1; i >= 0; i-- {
			releases[i]()
		}
	}()
	for _, entry := range configs {
		state := entry.Config.StateDir
		release, err := holdStandaloneServeAccess(state)
		if err != nil {
			return err
		}
		releases = append(releases, release)
		profile, err := controlProfileLease(state, false)
		if err != nil {
			return err
		}
		releases = append(releases, profile)
		if err := checkWriterSchema(ctx, state); err != nil {
			return err
		}
	}
	center, err := control.NewTenantCenter(ctx, configs)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, center.Close()) }()
	return center.Serve(ctx, address)
}
