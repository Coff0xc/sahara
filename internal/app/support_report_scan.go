package app

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"github.com/Coff0xc/sahara/internal/backup"
	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/store"
)

type supportScan struct {
	mode   string
	checks map[string]string
}

func (s *supportScan) inspect(ctx context.Context, path string) {
	c := s.checks
	c["site"] = "site_unavailable"
	if !supportLocalPath(path) || !privateDirVolume(path) {
		return
	}
	site, err := selectExistingSite(path)
	if errors.Is(err, errSiteRetired) || errors.Is(err, errRetireMarker) {
		c["site"] = "site_verified"
		c["access"] = "marker_invalid"
		if errors.Is(err, errSiteRetired) {
			s.mode = "retired"
			c["access"] = "retired"
		}
		return
	}
	if err != nil {
		return
	}
	c["site"] = "site_verified"
	root := site.root
	held := 0
	for _, role := range localRoles {
		if !supportLocalPath(filepath.Join(root, role, ".env")) {
			c["profile"] = "profile_invalid"
			c["access"] = "busy"
			return
		}
		switch roleOwnership(root, role) {
		case "held":
			held++
		case "unmanaged_or_stopped":
		default:
			c["profile"] = "profile_invalid"
			c["access"] = "busy"
			return
		}
	}
	var release func()
	switch held {
	case 0:
		release, err = holdAccessLease(root)
	case len(localRoles):
		// Running managed roles retain both the supervisor and manifest
		// leases. Three unrelated file locks alone are insufficient.
		if unlock, e := lockSupervisor(root, true); e == nil {
			unlock()
			c["access"] = "busy"
			return
		}
		if unlock, e := lockSiteManifest(root, true); e == nil {
			unlock()
			c["access"] = "busy"
			return
		}
		release, err = lockSiteManifest(root, false)
	default:
		c["access"] = "mixed"
		return
	}
	if err != nil {
		c["access"] = "busy"
		return
	}
	defer release()
	if site.check() != nil {
		c["access"] = "changed"
		return
	}
	if held == 0 {
		ports, err := reserveSite(site.site)
		if err != nil {
			c["ports"] = "ports_busy"
			c["access"] = "busy"
			return
		}
		defer ports()
		s.mode = "offline"
		c["access"] = "offline"
		c["ports"] = "ports_free"
	} else {
		c["access"] = "busy"
	}
	cfg := map[string]config.Config{}
	var inputs []retentionInput
	for _, role := range localRoles {
		f, err := readRetentionInput(ctx, filepath.Join(root, role, ".env"), 64<<10)
		if err != nil {
			c["profile"] = "profile_invalid"
			return
		}
		inputs = append(inputs, f)
		p, err := site.site.roleConfig(root, role)
		if err != nil || p.RecoveryReplica != "" {
			c["profile"] = "profile_invalid"
			return
		}
		cfg[role] = p
	}
	// Revalidate the immutable scope before retaining any observations.
	defer func() {
		stable := site.check() == nil
		for _, f := range inputs {
			stable = stable && f.unchanged(ctx)
		}
		ownership := "unmanaged_or_stopped"
		if held > 0 {
			ownership = "held"
		}
		for _, role := range localRoles {
			stable = stable && roleOwnership(root, role) == ownership
		}
		if !stable {
			s.mode = "unknown"
			s.checks = map[string]string{"site": "changed"}
		}
	}()
	hub, httpNode, sshNode := cfg["control"], cfg["sensor"], cfg["terminal"]
	if hub.ControlURL != httpNode.ControlURL || hub.ControlURL != sshNode.ControlURL ||
		httpNode.SensorToken != sshNode.SensorToken || httpNode.EvidenceKey != sshNode.EvidenceKey ||
		httpNode.PrivacyKey != sshNode.PrivacyKey || httpNode.PersonaSeed != sshNode.PersonaSeed ||
		httpNode.CorrelationKey != sshNode.CorrelationKey {
		c["profile"] = "profile_invalid"
		return
	}
	c["profile"] = "profile_ok"
	if held > 0 {
		s.mode = "online"
		c["access"] = "online"
	}
	if held == 0 && checkLocalEnvironment() != nil {
		c["profile"] = "environment"
	}
	s.supportLocalFacts(root, hub)
	// Bound each role's own inputs before letting doctor or a live probe read
	// them. A broken control CA must not be reported as a sensor HTTPS fault
	// (or the reverse), even though both live in the sensor directory.
	controlFiles := []supportTLSInput{
		{hub.ControlTLSCert, 1 << 20}, {hub.ControlTLSKey, 1 << 20},
		{httpNode.ControlCA, 1 << 20}, {sshNode.ControlCA, 1 << 20},
	}
	sensorFiles := []supportTLSInput{
		{httpNode.SensorTLSCert, sensorTLSChainLimit},
		{httpNode.SensorTLSKey, sensorTLSFileLimit}, {httpNode.SensorTLSCA, sensorTLSFileLimit},
	}
	c["tls"] = supportTLSCheck(ctx, root, &inputs, "control.tls", "tls", controlFiles, func(d *doctorReport) {
		d.inspectControlTLS(hub, httpNode, sshNode)
	})
	c["sensor_tls"] = supportTLSCheck(ctx, filepath.Join(root, "sensor"), &inputs, "sensor.tls", "sensor_tls", sensorFiles, func(d *doctorReport) {
		d.inspectSensorTLS(httpNode)
	})
	if held > 0 {
		s.online(ctx, site, httpNode)
		return
	}
	s.offline(ctx, root, cfg)
}

type supportTLSInput struct {
	name  string
	limit int64
}

// Only translate the fixed doctor status. Do not retain diagnostic strings,
// file names, digests, certificates or exact expiry dates in support reports.
func supportTLSCheck(ctx context.Context, root string, inputs *[]retentionInput, check, prefix string, files []supportTLSInput, inspect func(*doctorReport)) string {
	for _, f := range files {
		if f.name == "" {
			continue
		}
		if !snapshotUnder(root, f.name) || !supportLocalPath(f.name) {
			return prefix + "_invalid"
		}
		ref, err := readRetentionInput(ctx, f.name, f.limit)
		if err != nil {
			return prefix + "_invalid"
		}
		*inputs = append(*inputs, ref)
	}
	doc := doctorReport{ControlSchema: store.SchemaVersion, Passed: true}
	inspect(&doc)
	for _, v := range doc.Checks {
		if v.Name != check {
			continue
		}
		switch v.Status {
		case "pass":
			return prefix + "_ok"
		case "disabled":
			return prefix + "_disabled"
		case "warning", "warn":
			return prefix + "_due"
		}
	}
	return prefix + "_invalid"
}

func (s *supportScan) supportLocalFacts(root string, hub config.Config) {
	c := s.checks
	switch free, err := storage.Available(root); {
	case err != nil:
		c["disk"] = "disk_unknown"
	case free <= max(256, int64(hub.MinimumDiskMB))<<20:
		c["disk"] = "disk_low"
	default:
		c["disk"] = "disk_ok"
	}
	history, err := loadRestartJournal(root, hub.AuditKey)
	now := time.Now().UTC()
	switch {
	case err != nil:
		c["journal"] = "journal_invalid"
	case len(history.Events) == 0:
		c["journal"] = "journal_absent"
	default:
		last := history.Events[len(history.Events)-1]
		c["journal"] = "journal_interrupted"
		if last.Time > now.Unix() {
			c["journal"] = "journal_invalid"
		} else if last.State == "cancelled" || last.State == "running" && s.mode == "online" {
			c["journal"] = "journal_ok"
		}
	}
	receipt := backup.LastRehearsal(hub.StateDir, hub.AuditKey, now)
	switch receipt.State {
	case "unreported":
		c["checkpoint"] = "checkpoint_missing"
	case "recorded":
		c["checkpoint"] = "checkpoint_recent"
		if now.Sub(time.Unix(receipt.VerifiedAt, 0)) > 7*24*time.Hour {
			c["checkpoint"] = "checkpoint_old"
		}
	default:
		c["checkpoint"] = "checkpoint_unknown"
	}
}

// siteStatusFor sends no credentials and accepts only fixed loopback health
// routes from roleConfig. Do not open the active database or run doctor.
func (s *supportScan) online(ctx context.Context, site existingSite, node config.Config) {
	collectors := make([]siteRoleStatus, 0, 2)
	for _, role := range localRoles {
		if roleOwnership(site.root, role) != "held" {
			s.mode = "unknown"
			s.checks = map[string]string{"site": "changed"}
			return
		}
		if role == "control" && s.checks["tls"] == "tls_invalid" {
			continue
		}
		if role == "sensor" && s.checks["sensor_tls"] == "sensor_tls_invalid" {
			continue
		}
		sample := siteStatusFor(ctx, site.root, site.site, node, role, time.Time{})
		switch sample.State {
		case "ready":
			s.checks[role] = "ready"
		case "degraded":
			s.checks[role] = "degraded"
		case "stale":
			s.checks[role] = "stale"
		default:
			s.checks[role] = "probe_unknown"
		}
		if role != "control" {
			collectors = append(collectors, sample)
		}
	}
	s.checks["delivery"] = supportDeliveryReason(collectors)
}

func supportDeliveryReason(collectors []siteRoleStatus) string {
	pending, complete := false, len(collectors) == 2
	for _, sample := range collectors {
		// A failed or stale probe may have decoded a pending field before
		// rejecting its state. That field is not a confirmed queue reading.
		if (sample.State != "ready" && sample.State != "degraded") || sample.Pending == nil || *sample.Pending < 0 {
			complete = false
			continue
		}
		pending = pending || *sample.Pending > 0
	}
	switch {
	case pending && !complete:
		return "pending_incomplete"
	case pending:
		return "pending"
	case !complete:
		return "queue_unknown"
	default:
		return "no_pending"
	}
}

func (s *supportScan) offline(ctx context.Context, root string, cfg map[string]config.Config) {
	c := s.checks
	path := filepath.Join(root, "control", "control.db")
	if !cleanLocalDatabase(path) {
		c["schema"] = "sidecars"
		return
	}
	d := doctorReport{ControlSchema: store.SchemaVersion, Passed: true}
	d.inspectDatabase(ctx, cfg["control"], cfg["sensor"])
	for _, v := range d.Checks {
		pass := v.Status == "pass"
		switch v.Name {
		case "database":
			c["schema"] = "database_invalid"
		case "database.schema":
			switch {
			case pass:
				c["schema"] = "schema_ok"
			case d.DatabaseSchema == previousSiteSchema:
				c["schema"] = "upgrade_required"
			default:
				c["schema"] = "schema_incompatible"
			}
		case "database.audit":
			c["audit"] = "audit_invalid"
			if pass {
				c["audit"] = "audit_ok"
			}
		case "node.registration":
			c["registration"] = "registration_invalid"
			if pass {
				c["registration"] = "registration_ok"
			}
		}
	}
	if !d.Passed || c["registration"] != "registration_ok" {
		return
	}
	// Zero snapshot budget prevents temporary copies of a live WAL. Only
	// storage's read-only aggregate assessment is consumed here.
	opts := storage.Options{Root: root, Site: true, Settings: cfg, MaxSnapshotBytes: 0}
	report, err := storage.Inspect(ctx, opts)
	if err != nil {
		c["storage"] = "storage_unknown"
		return
	}
	a := storage.Assess(report, opts, storage.Thresholds{WarnPercent: 80, CriticalPercent: 95, MinFreeMiB: 256, WarnDays: 7, QueueAge: 15 * time.Minute})
	s.storage(a)
	if !cfg["control"].RetentionArchiveRequired && c["retention"] == "retention_clear" {
		c["retention"] = "retention_disabled"
	}
}
func (s *supportScan) storage(a storage.Assessment) {
	c := s.checks
	c["storage"] = "storage_ok"
	if !a.Sample.Complete {
		c["storage"] = "storage_unknown"
	}
	for _, f := range a.Findings {
		switch f.Code {
		case "free_space_low":
			c["disk"] = "disk_low"
		case "quota_pressure":
			if f.Level == "critical" {
				c["quota"] = "quota_critical"
			} else if c["quota"] == "" {
				c["quota"] = "quota_warning"
			}
		case "nodes_at_ssh_limit", "accounts_at_change_limit", "cases_at_assignment_limit":
			if c["quota"] == "" {
				c["quota"] = "quota_warning"
			}
		case "old_backlog", "dead_letters":
			c["backlog"] = "backlog"
		case "archive_due":
			c["retention"] = "archive_due"
		default:
			c["storage"] = "storage_unknown"
		}
	}
	if c["storage"] == "storage_ok" {
		if c["quota"] == "" {
			c["quota"] = "below_limits"
		}
		if c["backlog"] == "" {
			c["backlog"] = "backlog_clear"
		}
		if c["retention"] == "" {
			c["retention"] = "retention_clear"
		}
	}
}
