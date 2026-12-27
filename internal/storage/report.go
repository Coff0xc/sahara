// Package storage inventories a local Sahara deployment without opening
// any source database for writing or returning user-controlled identifiers.
package storage

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/serviceaccount"
)

var ErrUnsafe = errors.New("storage report requires separate private local paths without links or special files")

type Options struct {
	Root, BackupDir, Replica, Baseline string
	Site                               bool
	Settings                           map[string]config.Config
	MaxSnapshotBytes                   int64
}

type Footprint struct {
	Files     int   `json:"files"`
	Bytes     int64 `json:"logical_bytes"`
	Allocated int64 `json:"allocated_bytes"`
}

type Domain struct {
	Role   string `json:"role"`
	Kind   string `json:"domain"`
	Policy string `json:"retention"`
	Footprint
	WAL        int64       `json:"wal_bytes"`
	SHM        int64       `json:"shm_bytes"`
	Journal    int64       `json:"rollback_journal_bytes"`
	Status     string      `json:"status"`
	Statistics *Statistics `json:"statistics"`
	files      map[string]os.FileInfo
	path       string
}

type Report struct {
	Format       string            `json:"format"`
	CheckedAt    time.Time         `json:"checked_at"`
	Complete     bool              `json:"complete"`
	Profile      string            `json:"profile"`
	Settings     string            `json:"settings"`
	BackupScope  string            `json:"backup_scope"`
	ReplicaScope string            `json:"replica_scope"`
	Live         Footprint         `json:"runtime"`
	Copies       Footprint         `json:"backups_and_archives"`
	Replica      Footprint         `json:"replica"`
	Other        Footprint         `json:"supporting_and_unclassified"`
	Total        Footprint         `json:"total"`
	Free         map[string]*int64 `json:"available_bytes"`
	Warnings     []string          `json:"warnings"`
	Domains      []*Domain         `json:"domains"`
	Trend        *Trend            `json:"trend,omitempty"`
	MAC          string            `json:"sample_mac,omitempty"`
}

func (f *Footprint) add(size, allocated int64) {
	f.Files++
	f.Bytes += size
	f.Allocated += allocated
}

var databases = map[string]string{
	"control.db": "control", "outbox.db": "http_outbox", "terminal-outbox.db": "ssh_outbox",
	"agent-outbox.db": "agent_outbox", "agent-state.db": "agent_state", "ai-events.db": "ai_journal",
	"trials.db": "trials", "publicai-budget.db": "publicai_budget", "operators.db": "operators",
}

var policies = map[string]string{
	"control": "per_table_retention", "http_outbox": "ack_or_verified_archive",
	"ssh_outbox": "ack_or_verified_archive", "agent_outbox": "ack_or_quarantine",
	"agent_state": "execution_and_object_expiry", "ai_journal": "hard_limit_manual_migration",
	"trials": "per_trial_limit_no_auto_prune", "publicai_budget": "utc_day_and_60s_windows",
	"operators": "persistent_accounts_and_changes", "service_accounts": "expiry_and_revocation_markers",
	"backup": "independent_backup_policy", "archive": "independent_archive_policy",
	"replica": "paired_replica", "other": "not_classified",
}

var companions = []string{"-wal", "-shm", "-journal"}

func splitFile(name string) (string, string) {
	for _, suffix := range companions {
		if main, ok := strings.CutSuffix(name, suffix); ok {
			return main, suffix
		}
	}
	return name, ""
}

// CanonicalDirectory validates the selected directory before reading a profile.
// Canonical parent paths accommodate platform aliases such as macOS /var.
func CanonicalDirectory(path string) (string, error) {
	if strings.TrimSpace(path) == "" || strings.HasPrefix(filepath.FromSlash(path), `\\`) {
		return "", ErrUnsafe
	}
	abs, err := filepath.Abs(path)
	if err != nil || privatefile.CheckDirectory(abs) != nil {
		return "", ErrUnsafe
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil || strings.HasPrefix(resolved, `\\`) || filepath.Dir(resolved) == resolved || privatefile.CheckDirectory(resolved) != nil {
		return "", ErrUnsafe
	}
	return resolved, nil
}

func inside(dir, target string) bool {
	rel, err := filepath.Rel(dir, target)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

// OpenPrivate opens a regular, single-link file for reading and verifies
// that its identity has not changed since the platform ACL check.
func OpenPrivate(path string) (*os.File, error) {
	info, err := privatefile.StatRegular(path)
	if err != nil {
		return nil, ErrUnsafe
	}
	if _, err := allocation(path, info); err != nil {
		return nil, ErrUnsafe
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, ErrUnsafe
	}
	if opened, err := file.Stat(); err != nil || !os.SameFile(info, opened) {
		file.Close()
		return nil, ErrUnsafe
	}
	return file, nil
}

// Available reports local free space for the caller on this volume.
func Available(path string) (int64, error) {
	n, err := freeBytes(path)
	if err != nil || n < 0 {
		return 0, ErrUnsafe
	}
	return n, nil
}

type scan struct {
	*Report
	Options
	groups      map[string]*Domain
	replicaPath string
}

func Inspect(ctx context.Context, options Options) (Report, error) {
	return inspect(ctx, options, time.Now().UTC())
}

func inspect(ctx context.Context, options Options, now time.Time) (Report, error) {
	s := scan{Options: options, groups: map[string]*Domain{}, Report: &Report{
		Format: "sahara-storage-v1", CheckedAt: now, Complete: true, Profile: "state", Settings: "private_env",
		BackupScope: "under_root", ReplicaScope: "not_selected",
		Free: map[string]*int64{}, Warnings: []string{}, Domains: []*Domain{},
	}}
	if s.Site {
		s.Profile = "site"
	} else if _, known := s.Options.Settings["state"]; !known {
		s.Report.Settings = "unknown"
		s.Warnings = append(s.Warnings, "deployment_limits_unknown")
	}
	root, err := CanonicalDirectory(s.Root)
	if err != nil {
		return Report{}, ErrUnsafe
	}
	s.Root = root
	if s.BackupDir != "" {
		backup, err := CanonicalDirectory(s.BackupDir)
		if err != nil || inside(root, backup) || inside(backup, root) {
			return Report{}, ErrUnsafe
		}
		s.BackupDir = backup
		s.BackupScope = "under_root_and_explicit_directory"
	}
	if s.Options.Replica != "" {
		dir, err := CanonicalDirectory(filepath.Dir(s.Options.Replica))
		if err != nil {
			return Report{}, ErrUnsafe
		}
		s.replicaPath = filepath.Join(dir, filepath.Base(s.Options.Replica))
		if _, suffix := splitFile(s.replicaPath); suffix != "" || (s.BackupDir != "" && inside(s.BackupDir, s.replicaPath)) {
			return Report{}, ErrUnsafe
		}
		if inside(root, s.replicaPath) {
			if _, exists := databases[filepath.Base(s.replicaPath)]; exists {
				return Report{}, ErrUnsafe
			}
		}
		if _, err := privatefile.StatRegular(s.replicaPath); err != nil {
			return Report{}, ErrUnsafe
		}
		s.ReplicaScope = "explicit_file"
		if !inside(root, s.replicaPath) {
			s.volume("replica", dir)
			for _, suffix := range append([]string{""}, companions...) {
				path := s.replicaPath + suffix
				if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) && suffix != "" {
					continue
				}
				if err := s.measure(path, "replica", "replica", suffix); err != nil {
					return Report{}, err
				}
			}
		}
	}
	s.volume("state", root)
	if err := s.walk(ctx, root, false); err != nil {
		return Report{}, err
	}
	if s.BackupDir != "" {
		s.volume("backup", s.BackupDir)
		if err := s.walk(ctx, s.BackupDir, true); err != nil {
			return Report{}, err
		}
	}
	if s.Live.Files == 0 || (s.Site && s.groups["control/control"] == nil) {
		s.Complete = false
		s.Warnings = append(s.Warnings, "no_recognized_runtime_data")
	}
	if s.replicaPath != "" && s.Report.Replica.Files == 0 {
		return Report{}, ErrUnsafe
	}
	needsReplica := false
	for _, d := range s.Domains {
		if ctx.Err() != nil {
			return Report{}, ctx.Err()
		}
		cfg, known := s.Options.Settings[d.Role]
		switch d.Kind {
		case "other", "backup", "archive", "replica":
			d.Status = "size_only"
		case "service_accounts":
			d.Statistics, d.Status = accounts(cfg, known, now)
		default:
			d.Statistics, d.Status = d.query(ctx, cfg, known, now, s.Options)
		}
		if d.Status != "ok" && d.Status != "size_only" {
			s.Complete = false
		}
		if d.Kind == "control" && (cfg.RecoveryReplica != "" || (d.Statistics != nil && d.Statistics.Counters["paired"] != 0)) {
			needsReplica = true
		}
	}
	if needsReplica && s.replicaPath == "" {
		s.Complete = false
		s.Warnings = append(s.Warnings, "paired_replica_not_measured")
	}
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	slices.SortFunc(s.Domains, func(a, b *Domain) int { return strings.Compare(a.Role+"/"+a.Kind, b.Role+"/"+b.Kind) })
	if err := s.compare(); err != nil {
		return Report{}, err
	}
	return *s.Report, nil
}

func (s *scan) volume(label, path string) {
	free, err := freeBytes(path)
	if err != nil || free < 0 {
		s.Free[label] = nil
		s.Complete = false
		s.Warnings = append(s.Warnings, label+"_space_unavailable")
		return
	}
	s.Free[label] = &free
}

func (s *scan) walk(ctx context.Context, root string, backup bool) error {
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || entry.Type()&os.ModeSymlink != 0 {
			return ErrUnsafe
		}
		if entry.IsDir() {
			if privatefile.CheckDirectory(path) != nil {
				return ErrUnsafe
			}
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil || !filepath.IsLocal(rel) {
			return ErrUnsafe
		}
		parts := strings.Split(filepath.ToSlash(rel), "/")
		role := "state"
		if s.Site {
			role = "site"
			if len(parts) > 1 {
				switch parts[0] {
				case "control", "sensor", "terminal", "agent", "aidecoy", "trial", "publicai":
					role, parts = parts[0], parts[1:]
				}
			}
		}
		main, suffix := splitFile(entry.Name())
		kind := "other"
		switch {
		case backup:
			role, kind = "backup", "backup"
			if strings.HasSuffix(main, ".seg") {
				kind = "archive"
			}
		case s.replicaPath != "" && filepath.Join(filepath.Dir(path), main) == s.replicaPath:
			role, kind = "replica", "replica"
		case len(parts) > 1 && (parts[0] == "archive" || parts[0] == "archives"):
			kind = "archive"
		case len(parts) > 1 && (parts[0] == "backup" || parts[0] == "backups" || parts[0] == "checkpoints"):
			kind = "backup"
		case len(parts) == 2 && parts[0] == "service-accounts":
			kind = "service_accounts"
		case len(parts) == 1 && databases[main] != "":
			kind = databases[main]
		case strings.HasSuffix(main, ".db") && strings.HasPrefix(main, "control-"):
			kind = "backup"
		}
		return s.measure(path, role, kind, suffix)
	})
}

func (s *scan) measure(path, role, kind, suffix string) error {
	info, err := privatefile.StatRegular(path)
	if err != nil {
		return ErrUnsafe
	}
	bytes, err := allocation(path, info)
	if err != nil || bytes < 0 || info.Size() < 0 {
		return ErrUnsafe
	}
	key := role + "/" + kind
	d := s.groups[key]
	if d == nil {
		d = &Domain{Role: role, Kind: kind, Policy: policies[kind], files: map[string]os.FileInfo{}}
		s.groups[key] = d
		s.Domains = append(s.Domains, d)
	}
	target := &s.Live
	switch kind {
	case "other":
		target = &s.Other
	case "backup", "archive":
		target = &s.Copies
	case "replica":
		target = &s.Report.Replica
	case "service_accounts":
	default:
		d.path = strings.TrimSuffix(path, suffix)
		d.files[suffix] = info
	}
	switch suffix {
	case "-wal":
		d.WAL += info.Size()
	case "-shm":
		d.SHM += info.Size()
	case "-journal":
		d.Journal += info.Size()
	}
	target.add(info.Size(), bytes)
	s.Total.add(info.Size(), bytes)
	d.Footprint.add(info.Size(), bytes)
	return nil
}

func accounts(cfg config.Config, known bool, now time.Time) (*Statistics, string) {
	if !known || len(cfg.AuditKey) < 32 {
		return nil, "configuration_unavailable"
	}
	entries, err := (serviceaccount.Registry{StateDir: cfg.StateDir, AuditKey: cfg.AuditKey}).List(now)
	if err != nil {
		return nil, "account_verification_failed"
	}
	stats := newStats()
	stats.Counters = map[string]int64{"active": 0, "expired": 0, "revoked": 0, "not_yet_valid": 0}
	for _, account := range entries {
		stats.Counters[account.Status]++
	}
	return stats, "ok"
}
