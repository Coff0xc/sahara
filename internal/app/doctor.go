package app

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/nodes"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	"github.com/Coff0xc/sahara/internal/store"
)

type doctorReport struct {
	Version          string        `json:"version"`
	ControlSchema    int           `json:"control_schema"`
	DatabaseSchema   int           `json:"database_schema,omitempty"`
	Passed           bool          `json:"passed"`
	Checks           []doctorCheck `json:"checks"`
	retiredTLSAt     time.Time
	archivedSensorAt time.Time
	renewTLS         bool
}

type doctorCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}

func (r *doctorReport) add(name, status, detail string) {
	if status == "fail" {
		r.Passed = false
	}
	r.Checks = append(r.Checks, doctorCheck{name, status, detail})
}

func runDoctor(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("doctor", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dir := flags.String("site", defaultLocalSite, "stopped local site created by setup")
	asJSON := flags.Bool("json", false, "print a redacted machine-readable report")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *dir == "" {
		return errors.New("doctor requires a site directory")
	}
	root, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	report := doctorReport{Version: control.Version, ControlSchema: store.SchemaVersion, Passed: true}
	report.inspectStopped(ctx, root)
	if err := ctx.Err(); err != nil {
		return err
	}
	if *asJSON {
		if err := json.NewEncoder(stdout).Encode(report); err != nil {
			return err
		}
	} else {
		if _, err := fmt.Fprintf(stdout, "Sahara %s (control schema %d), stopped local site preflight\n", report.Version, report.ControlSchema); err != nil {
			return err
		}
		for _, check := range report.Checks {
			if _, err := fmt.Fprintf(stdout, "[%s] %s: %s\n", check.Status, check.Name, check.Detail); err != nil {
				return err
			}
		}
	}
	if !report.Passed {
		return errors.New("local site preflight failed; review the reported checks before starting")
	}
	return nil
}

// A standalone stopped-site diagnostic must exclude all managed writers and
// the supervisor even when its role listeners have not bound yet. Internal
// callers of inspect already own their corresponding maintenance leases.
func (r *doctorReport) inspectStopped(ctx context.Context, root string) {
	if _, err := readLocalSite(root); err != nil {
		r.add("site", "fail", err.Error())
		return
	}
	if err := requireSiteActive(root); err != nil {
		r.add("site.retirement", "fail", err.Error())
		return
	}
	release, err := holdAccessLease(root)
	if err != nil {
		r.add("site.ownership", "fail", "Cannot obtain exclusive stopped-site ownership. Stop managed roles and wait for maintenance before checking the offline database.")
		return
	}
	defer release()
	r.add("site.ownership", "pass", "Exclusive supervisor and site maintenance leases held during inspection.")
	r.inspect(ctx, root)
}

// Only bounded messages leave the preflight. Never format database, TLS or
// configuration errors into a report that might be shared with support.
func (r *doctorReport) inspect(ctx context.Context, root string) {
	if localDirectory(root) == nil {
		if err := requireSiteActive(root); err != nil {
			r.add("site.retirement", "fail", err.Error())
			return
		}
	}
	r.inspectLocal(ctx, root, true)
}

// Snapshot verification inspects an isolated restore without opening any
// listeners. Creation reserves the ports for the entire operation itself.
func (r *doctorReport) inspectLocal(ctx context.Context, root string, probePorts bool) {
	site, err := readLocalSite(root)
	if err != nil {
		r.add("site", "fail", err.Error())
		return
	}
	r.add("site", "pass", "Private local site manifest and listener settings validated.")
	if err := checkLocalEnvironment(); err != nil {
		r.add("environment", "fail", err.Error())
	}
	roles := map[string]config.Config{}
	controlFree := !probePorts
	for _, role := range localRoles {
		cfg, err := site.roleConfig(root, role)
		if err != nil {
			r.add(role+".config", "fail", err.Error())
		} else {
			roles[role] = cfg
			r.add(role+".config", "pass", "Private directory, role identity and required credentials validated.")
		}
		if !probePorts {
			continue
		}
		addr := site.address(role)
		listener, err := net.Listen("tcp4", addr)
		if err != nil {
			r.add(role+".listener", "fail", addr+" is busy or unavailable. Stop existing services before preflight.")
		} else {
			// Hold all successful reservations only while checking a stopped site.
			// No connection is accepted and no process is left listening.
			defer listener.Close()
			r.add(role+".listener", "pass", addr+" can be bound on loopback.")
			if role == "control" {
				controlFree = true
			}
		}
	}
	if len(roles) != len(localRoles) {
		r.add("cross_role", "skipped", "Correct role configuration errors before checking the site database and TLS.")
		return
	}
	hub, httpNode, sshNode := roles["control"], roles["sensor"], roles["terminal"]
	if hub.ControlURL != httpNode.ControlURL || hub.ControlURL != sshNode.ControlURL ||
		httpNode.SensorToken != sshNode.SensorToken || httpNode.EvidenceKey != sshNode.EvidenceKey ||
		httpNode.PrivacyKey != sshNode.PrivacyKey || httpNode.PersonaSeed != sshNode.PersonaSeed ||
		httpNode.CorrelationKey != sshNode.CorrelationKey {
		r.add("cross_role", "fail", "Control URLs or local node identities disagree. Review both node configurations.")
		return
	}
	r.add("cross_role", "pass", "Both collectors use the same registered-node settings and control URL.")
	r.inspectTLS(hub, httpNode, sshNode)
	if !controlFree {
		r.add("database", "skipped", "Stop the control process before checking its offline database.")
		return
	}
	r.inspectDatabase(ctx, hub, httpNode)
	r.inspectOperators(ctx, hub)
}

func (r *doctorReport) inspectOperators(ctx context.Context, hub config.Config) {
	registry := operator.Registry{StateDir: hub.StateDir, AuditKey: hub.AuditKey}
	now := time.Now()
	users, err := registry.List(ctx, now)
	if err != nil {
		r.add("control.operators", "fail", "Cannot validate the private operator registry. Preserve the original registry and audit key.")
		return
	}
	var approver, evidence bool
	var expiring int
	for _, u := range users {
		if u.Status != "active" || u.Login == operator.OIDC {
			continue
		}
		if u.Expires <= now.Add(72*time.Hour).Unix() {
			expiring++
		}
		switch u.Role {
		case operator.Approver:
			approver = true
		case operator.Evidence:
			evidence = true
		}
	}
	switch {
	case len(users) == 0:
		r.add("control.operators", "disabled", "No named operators have been provisioned.")
	case expiring > 0:
		r.add("control.operators", "warn", "One or more active local operator keys expire within 72 hours. Review operator list and rotate as needed.")
	default:
		r.add("control.operators", "pass", "Current operator records validated.")
	}
	switch {
	case !hub.RequireEvidenceApproval:
		r.add("control.evidence_approval", "disabled", "The site owner's token permits direct access to retained source evidence.")
	case !approver || !evidence:
		r.add("control.evidence_approval", "warn", "Owner access disabled. To read retained raw evidence, provision separate active evidence and approver accounts.")
	default:
		r.add("control.evidence_approval", "pass", "Separate active evidence and approver accounts are provisioned. Owner access to raw evidence is disabled.")
	}
}

func cleanLocalDatabase(path string) bool {
	if _, err := os.Lstat(path + "-journal"); !errors.Is(err, os.ErrNotExist) {
		return false
	}
	// A mode=ro snapshot can leave an empty WAL and a shared-memory
	// index after the last reader closes. A zero-byte WAL has no frames.
	// Never discard any sidecar or ignore a nonempty WAL.
	wal, walErr := privatefile.StatRegular(path + "-wal")
	_, shmErr := privatefile.StatRegular(path + "-shm")
	if errors.Is(walErr, os.ErrNotExist) {
		return errors.Is(shmErr, os.ErrNotExist)
	}
	return walErr == nil && wal.Size() == 0 && (shmErr == nil || errors.Is(shmErr, os.ErrNotExist))
}

func (r *doctorReport) inspectDatabase(ctx context.Context, hub, node config.Config) {
	path := filepath.Join(hub.StateDir, "control.db")
	if _, err := privatefile.StatRegular(path); err != nil {
		r.add("database", "fail", "Missing or non-private control database. Check permissions and restore the correct site backup if needed.")
		return
	}
	if !cleanLocalDatabase(path) {
		r.add("database", "fail", "SQLite sidecars present. Require a clean shutdown or offline recovery. Do not delete sidecars.")
		return
	}
	// This command is only for a clean, quiescent site. Immutable read-only
	// opening avoids creating a WAL or SHM file or performing migrations.
	dsn, err := sqliteutil.DSN(path, url.Values{"mode": {"ro"}, "immutable": {"1"}, "_pragma": {"query_only(ON)", "trusted_schema(OFF)"}})
	if err != nil {
		r.add("database", "fail", "Invalid database path.")
		return
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		r.add("database", "fail", "Cannot open the stopped control database.")
		return
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&r.DatabaseSchema); err != nil || r.DatabaseSchema != r.ControlSchema {
		if err == nil && r.DatabaseSchema == 22 && store.SchemaVersion == 23 {
			r.add("database.schema", "fail", "This managed site needs a staged site-upgrade from schema 22 to 23. Keep the old site stopped and retain the original backup.")
		} else {
			r.add("database.schema", "fail", "Unreadable or incompatible schema. Review the backup and migration procedure before starting.")
		}
		return
	}
	r.add("database.schema", "pass", "Control schema matches this binary.")
	if r.ControlSchema == store.SchemaVersion {
		if err := store.VerifyControlAuthority(ctx, db); err != nil {
			r.add("database.authority", "fail", "A required control database authority or policy record is missing or invalid. Preserve the database and verify its backup.")
			return
		}
		r.add("database.authority", "pass", "Required control authority tables and current policy are present and readable.")
	}
	center := &store.Store{DB: db, AuditKey: []byte(hub.AuditKey)}
	var records int
	if valid, err := center.VerifyAudit(ctx); err != nil || !valid || db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM audit)").Scan(&records) != nil || records != 1 {
		r.add("database.audit", "fail", "Audit chain did not verify. Check the original audit key and database.")
		return
	}
	r.add("database.audit", "pass", "Nonempty control audit chain verified.")
	if r.ControlSchema == store.SchemaVersion {
		fence, err := center.RegionalActivityFence(ctx)
		if err != nil {
			r.add("database.regional_activity_fence", "fail", "Regional activity local confirmation or pending intent did not verify.")
			return
		}
		if fence != nil {
			r.add("database.regional_activity_fence", "pass", "Regional activity local confirmation and pending intent verified.")
		}
	}
	registry, err := nodes.New(center, hub.MaxNodes)
	if err != nil {
		r.add("node.registration", "fail", "Cannot open the control keyring.")
		return
	}
	id, active, err := registry.Authenticate(ctx, node.SensorToken)
	if err != nil || !active || id.ID != node.NodeID || id.PersonaSeed != node.PersonaSeed || id.EvidenceKey != node.EvidenceKey ||
		node.CorrelationKey != registry.SharedCorrelationKey() {
		r.add("node.registration", "fail", "Local node is inactive, revoked or mismatched. Check registration and key rotation.")
		return
	}
	if !cleanLocalDatabase(path) {
		r.add("database", "fail", "Control database changed during inspection. Retry offline.")
		return
	}
	r.add("node.registration", "pass", "Active registration and provisioned node material verified.")
}

func (r *doctorReport) inspectTLS(hub config.Config, collectors ...config.Config) {
	r.inspectControlTLS(hub, collectors...)
	if len(collectors) > 0 {
		r.inspectSensorTLS(collectors[0])
	}
}

func (r *doctorReport) inspectControlTLS(hub config.Config, collectors ...config.Config) {
	if hub.ControlTLSCert == "" {
		r.add("control.tls", "disabled", "Loopback HTTP only. No TLS certificate configured.")
		return
	}
	if _, err := privatefile.StatRegular(hub.ControlTLSKey); err != nil {
		r.add("control.tls", "fail", "The control private key is missing or not private.")
		return
	}
	pair, err := tls.LoadX509KeyPair(hub.ControlTLSCert, hub.ControlTLSKey)
	if err != nil || len(pair.Certificate) == 0 {
		r.add("control.tls", "fail", "Control certificate and key could not be loaded as a pair.")
		return
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		r.add("control.tls", "fail", "Cannot parse the control certificate.")
		return
	}
	intermediates := x509.NewCertPool()
	for _, der := range pair.Certificate[1:] {
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			r.add("control.tls", "fail", "Invalid intermediate certificate.")
			return
		}
		intermediates.AddCert(cert)
	}
	for _, node := range collectors {
		// Keep this offline check deterministic. Do not fetch missing issuer
		// certificates or perform any remote TLS probe.
		roots := x509.NewCertPool()
		info, err := os.Stat(node.ControlCA)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
			r.add("control.tls", "fail", "Set a local TRAP_CONTROL_CA file for each collector, up to 1 MiB.")
			return
		}
		pem, err := os.ReadFile(node.ControlCA)
		if err != nil || !roots.AppendCertsFromPEM(pem) {
			r.add("control.tls", "fail", "Cannot read the local collector CA bundle.")
			return
		}
		options := x509.VerifyOptions{DNSName: "127.0.0.1", Roots: roots, Intermediates: intermediates}
		if _, err := leaf.Verify(options); err != nil {
			// Only an authenticated disabled site can supply a historical
			// verification time. A normal doctor, startup or restore never can.
			if r.expiredWhileDisabled(leaf, options) {
				r.renewTLS = true
				continue
			}
			r.add("control.tls", "fail", "The certificate is expired, not yet valid, untrusted or does not cover 127.0.0.1.")
			return
		}
	}
	status := "pass"
	if time.Until(leaf.NotAfter) < 30*24*time.Hour {
		status = "warning"
	}
	r.add("control.tls", status, "Control certificate valid for both collectors until "+leaf.NotAfter.UTC().Format(time.RFC3339)+".")
}
