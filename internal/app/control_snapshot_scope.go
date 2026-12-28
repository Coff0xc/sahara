package app

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
)

const controlCipherLimit = 2*maxRetentionDatabase + 128<<20

func controlFileLimit(name string) int64 {
	switch name {
	case ".env":
		return 64 << 10
	case "operators.db", "control.db":
		return maxRetentionDatabase
	}
	if snapshotAccount.MatchString("control/" + name) {
		if strings.HasSuffix(name, ".revoked") {
			return 64
		}
		return 2048
	}
	return 0
}

// Reuse the site snapshot age stream. The exact file set distinguishes a
// standalone center from a managed site, a checkpoint and a device archive.
func controlArchiveScope(m siteManifest) error {
	if m.Format != snapshotFormat || m.Schema != store.SchemaVersion || m.Created.IsZero() ||
		m.Created.After(time.Now().UTC()) || len(m.Files) < 2 || len(m.Files) > maxSnapshotFiles {
		return errControlSnapshotScope
	}
	seen := make(map[string]bool, len(m.Files))
	for _, entry := range m.Files {
		if entry.Size <= 0 || entry.Size > controlFileLimit(entry.Name) || seen[entry.Name] || !proofDigest(entry.Hash) ||
			strings.HasSuffix(entry.Name, ".revoked") && !seen[strings.TrimSuffix(entry.Name, ".revoked")] {
			return errControlSnapshotScope
		}
		seen[entry.Name] = true
	}
	if !seen[".env"] || !seen["control.db"] {
		return errControlSnapshotScope
	}
	return nil
}

func (o *controlSnapshot) describe(m siteManifest) {
	o.report.Created = &m.Created
	o.report.Files = len(m.Files)
	for _, entry := range m.Files {
		o.report.Bytes += entry.Size
		if entry.Name == "operators.db" {
			o.report.OperatorDB = true
		}
		if strings.HasPrefix(entry.Name, "service-accounts/") {
			o.report.Services = true
		}
	}
}

// Reject mixed role data, unsupported files (even empty ones) and SQLite
// companions before reading any database. The local checkpoint health marker
// is never a transferable statement about the restored machine.
func inventoryControl(ctx context.Context, root string, body baselineBody, source bool) (siteManifest, error) {
	var empty siteManifest
	if !standaloneQuiet(filepath.Join(root, "control.db")) || !standaloneQuiet(filepath.Join(root, "operators.db")) {
		return empty, errControlSnapshotBusy
	}
	dir, err := os.Open(root)
	if err != nil {
		return empty, errControlSnapshotScope
	}
	entries, err := dir.ReadDir(6)
	if errors.Join(err, dir.Close()) != nil || len(entries) < 2 || len(entries) > 5 {
		return empty, errControlSnapshotScope
	}
	var names []string
	for _, item := range entries {
		switch item.Name() {
		case ".env", "control.db", "operators.db":
			names = append(names, item.Name())
		case "service-accounts":
			if !item.IsDir() {
				return empty, errControlSnapshotScope
			}
		case "control-backup-rehearsal.json":
			if _, err := privatefile.StatRegular(filepath.Join(root, item.Name())); !source || err != nil {
				return empty, errControlSnapshotScope
			}
		default:
			return empty, errControlSnapshotScope
		}
	}
	registry, err := baselineRegistries(root, body)
	if err != nil {
		return empty, err
	}
	if len(names)+len(registry) > maxSnapshotFiles {
		return empty, errControlSnapshotScope
	}
	for _, name := range registry {
		names = append(names, "service-accounts/"+name)
	}
	slices.Sort(names)
	m := siteManifest{Format: snapshotFormat, Schema: store.SchemaVersion, Created: time.Now().UTC(), source: map[string]os.FileInfo{}}
	for _, name := range names {
		f, err := readRetentionInput(ctx, filepath.Join(root, filepath.FromSlash(name)), controlFileLimit(name))
		if err != nil {
			return empty, errControlSnapshotScope
		}
		m.Files = append(m.Files, siteEntry{Name: name, Size: f.info.Size(), Hash: f.hash})
		m.source[name] = f.info
	}
	if err := controlArchiveScope(m); err != nil {
		return empty, err
	}
	return m, nil
}

// The provider settings are not in the backup. Never follow an arbitrary
// pathname supplied by a decrypted .env or provider file. The operator must
// name each permitted local OIDC input independently.
func (o *controlSnapshot) profile(root string) (config.Config, error) {
	c, err := config.LoadDirectory(root)
	if err != nil || c.StateDir != root || c.RequireSecrets("control") != nil || c.NodeID != "" || c.RecoveryReplica != "" ||
		c.OperatorOIDCFile != o.oidc {
		return config.Config{}, errControlSnapshotScope
	}
	if o.oidc != "" {
		raw, err := readUpdateFile(o.oidc, 16<<10)
		if err != nil {
			return config.Config{}, errControlSnapshotScope
		}
		defer clear(raw)
		var settings struct {
			CA string `json:"issuer_ca_file"`
		}
		if json.Unmarshal(raw, &settings) != nil || settings.CA != o.issuerCA {
			return config.Config{}, errControlSnapshotScope
		}
	}
	return c, nil
}

type controlInspection struct {
	hub      upgradeControlState
	accounts baselineState
	reserve  int64
}

func (o *controlSnapshot) inspect(ctx context.Context, root string, body baselineBody, renewed bool) (controlInspection, error) {
	var v controlInspection
	cfg, err := o.profile(root)
	if err != nil {
		return v, err
	}
	v.reserve = max(64<<20, int64(cfg.MinimumDiskMB)<<20)
	v.hub, err = inspectStandaloneControl(ctx, filepath.Join(root, "control.db"), cfg.AuditKey, store.SchemaVersion, false)
	if err != nil {
		return v, err
	}
	p := baselineInput{state: root}
	if o.op == "restore" {
		v.accounts, err = p.observeBaseline(ctx, body)
		if err != nil {
			return v, err
		}
		checked, err := (baselineReport{}).compare(body, v.accounts, renewed)
		if err != nil {
			o.report.Differences = checked.Differences
			return v, err
		}
	} else {
		v.accounts, err = p.inspectBaseline(ctx, body)
		if err != nil {
			return v, err
		}
	}
	o.report.Coverage = &v.hub.coverage
	o.report.Counts = &v.accounts.Counts
	o.report.Offsets, o.report.HighWater = &v.hub.offsets, &v.hub.highWater
	return v, nil
}

func compareRenewedControl(before, after controlInspection, original, recovered siteManifest) bool {
	a, b := before.hub, after.hub
	if a.coverage != b.coverage || a.nodes != b.nodes || a.offsets != b.offsets || a.highWater != b.highWater ||
		a.rows.Stream == b.rows.Stream || !maps.Equal(a.rows.Tables, b.rows.Tables) || len(original.Files) != len(recovered.Files) {
		return false
	}
	for i, entry := range original.Files {
		if entry.Name != recovered.Files[i].Name || entry.Name != "control.db" && entry != recovered.Files[i] {
			return false
		}
	}
	return true
}
