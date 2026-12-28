package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/serviceaccount"
	"github.com/Coff0xc/sahara/internal/staffsso"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

func (p baselineInput) lease() (func(), error) {
	if p.site == "" {
		for _, marker := range []string{"site.json", fleetNodeManifest, fleetAdminManifest, "outbox.db", "terminal-outbox.db"} {
			if _, err := os.Lstat(filepath.Join(p.state, marker)); !errors.Is(err, os.ErrNotExist) {
				return nil, errBaselineState
			}
		}
		release, err := controlProfileLease(p.state, true)
		if err != nil {
			return nil, errBaselineBusy
		}
		return release, nil
	}
	release, err := holdAccessLease(p.site)
	if err != nil {
		return nil, errBaselineBusy
	}
	s, err := readLocalSite(p.site)
	if err != nil {
		release()
		return nil, errBaselineState
	}
	unreserve, err := reserveSite(s)
	if err != nil {
		release()
		return nil, errBaselineBusy
	}
	return func() { unreserve(); release() }, nil
}

type baselineView struct {
	accessSite
	baselineState
	body  baselineBody
	files []retentionInput
	names []string
}

func (v *baselineView) bind(name string, value any) {
	v.Tags[name] = v.body.tag(v.cfg.AuditKey, name, value)
}
func (v *baselineView) watch(ctx context.Context, path string, limit int64) (string, error) {
	item, err := readRetentionInput(ctx, path, limit)
	if err != nil {
		return "", errBaselineState
	}
	v.files = append(v.files, item)
	return item.hash, nil
}

// Require a positive, independent declaration for each never-used registry.
// Absence on a restored directory is never taken as an empty account list.
func baselineRegistries(state string, b baselineBody) ([]string, error) {
	ops := filepath.Join(state, "operators.db")
	if !standaloneQuiet(ops) {
		return nil, errBaselineBusy
	}
	if _, err := os.Lstat(ops); b.NoOperators {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, errBaselineUser
		}
	} else if err != nil || !rollbackRegistry(ops) {
		return nil, errBaselineUser
	}
	dir := filepath.Join(state, "service-accounts")
	if b.NoServices {
		if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
			return nil, errBaselineService
		}
		return []string{}, nil
	}
	if privatefile.CheckDirectory(dir) != nil {
		return nil, errBaselineService
	}
	f, err := os.Open(dir)
	if err != nil {
		return nil, errBaselineService
	}
	names, err := f.Readdirnames(maxSnapshotFiles + 1)
	if f.Close() != nil || err != nil && !errors.Is(err, io.EOF) || len(names) == 0 || len(names) > maxSnapshotFiles {
		return nil, errBaselineService
	}
	slices.Sort(names)
	for _, n := range names {
		_, found := slices.BinarySearch(names, strings.TrimSuffix(n, ".revoked"))
		if !snapshotAccount.MatchString("control/service-accounts/"+n) || !found {
			return nil, errBaselineService
		}
	}
	return names, nil
}

func (p baselineInput) observeBaseline(ctx context.Context, body baselineBody) (baselineState, error) {
	state, err := p.inspectBaseline(ctx, body)
	if err != nil {
		return baselineState{}, err
	}
	body.State = state
	if err := body.valid(time.Now().UTC(), false); err != nil {
		return baselineState{}, err
	}
	return state, nil
}

// Inspection without a signed reference is useful when making an encrypted
// backup. It does not establish that the inspected state is current.
func (p baselineInput) inspectBaseline(ctx context.Context, body baselineBody) (baselineState, error) {
	var empty baselineState
	v := baselineView{body: body, baselineState: baselineState{Tags: map[string]string{}}}
	state := p.state
	if p.site != "" {
		state = filepath.Join(p.site, "control")
	}
	var err error
	v.names, err = baselineRegistries(state, body)
	if err != nil {
		return empty, err
	}
	if !body.NoOperators {
		if _, err := v.watch(ctx, filepath.Join(state, "operators.db"), maxRetentionDatabase); err != nil {
			return empty, errBaselineUser
		}
	}
	var profile string
	if p.site != "" {
		v.accessSite, err = loadAccessSite(ctx, p.site, true)
		if err != nil || p.op == "verify" && v.drift {
			return empty, errBaselineState
		}
		profile = v.hash("control/.env")
		v.bind("deployment", []string{v.hash("site.json"), v.hash("sensor/.env"), v.hash("terminal/.env")})
	} else {
		v.dbPath = filepath.Join(state, "control.db")
		if !standaloneQuiet(v.dbPath) {
			return empty, errBaselineBusy
		}
		profile, err = v.watch(ctx, filepath.Join(state, ".env"), 64<<10)
		if err != nil {
			return empty, errBaselineState
		}
		if _, err = v.watch(ctx, v.dbPath, maxRetentionDatabase); err != nil {
			return empty, errBaselineState
		}
		v.cfg, err = config.LoadDirectory(state)
		if err != nil || v.cfg.RequireSecrets("control") != nil || v.cfg.NodeID != "" || v.cfg.RecoveryReplica != "" {
			return empty, errBaselineState
		}
		v.bind("deployment", "standalone")
	}
	if err := v.profile(ctx, profile); err != nil {
		return empty, err
	}
	if err := v.control(ctx); err != nil {
		return empty, err
	}
	if err := v.users(ctx); err != nil {
		return empty, err
	}
	if err := v.integrations(ctx); err != nil {
		return empty, err
	}
	names, err := baselineRegistries(state, body)
	if err != nil || !slices.Equal(v.names, names) || p.site != "" && !v.unchanged(ctx) || p.site == "" && !standaloneQuiet(v.dbPath) {
		return empty, errBaselineBusy
	}
	for _, item := range v.files {
		if !item.unchanged(ctx) {
			return empty, errBaselineBusy
		}
	}
	return v.baselineState, nil
}

// OIDC grants are local records. Bind the provider settings and any explicit
// issuer CA without performing discovery, DNS queries or token exchange.
func (v *baselineView) profile(ctx context.Context, profile string) error {
	bindings := []string{profile}
	if path := v.cfg.OperatorOIDCFile; path != "" {
		local := func(name string) bool {
			if !filepath.IsAbs(name) || strings.HasPrefix(filepath.FromSlash(name), `\\`) {
				return false
			}
			clean, err := filepath.EvalSymlinks(name)
			return err == nil && clean == name
		}
		if !local(path) {
			return errBaselineState
		}
		pin, err := v.watch(ctx, path, 16<<10)
		if err != nil {
			return errBaselineState
		}
		bindings = append(bindings, pin)
		raw, err := readUpdateFile(path, 16<<10)
		if err != nil {
			return errBaselineState
		}
		defer clear(raw)
		var settings struct {
			CA string `json:"issuer_ca_file"`
		}
		if json.Unmarshal(raw, &settings) != nil {
			return errBaselineState
		}
		if settings.CA != "" {
			if !local(settings.CA) {
				return errBaselineState
			}
			pin, err := v.watch(ctx, settings.CA, 1<<20)
			if err != nil {
				return errBaselineState
			}
			bindings = append(bindings, pin)
		}
		if _, err := staffsso.Load(path); err != nil {
			return errBaselineState
		}
	}
	v.bind("control_config", bindings)
	return nil
}

func (v *baselineView) control(ctx context.Context) error {
	db, err := snapshotDatabase(v.dbPath)
	if err != nil {
		return errBaselineState
	}
	defer db.Close()
	if v.root == "" {
		state, err := verifyControlVersion(ctx, db, v.cfg.AuditKey, store.SchemaVersion)
		if err != nil || state.AuditEntries == 0 {
			return errBaselineState
		}
	}
	var stream, head string
	var seq int64
	const inventory = `SELECT (SELECT uuid FROM siem_stream WHERE id=1 AND (SELECT count(*) FROM siem_stream)=1),id,hash
 FROM audit WHERE NOT EXISTS (SELECT 1 FROM recovery_pair) ORDER BY id DESC LIMIT 1`
	if db.QueryRowContext(ctx, inventory).Scan(&stream, &seq, &head) != nil || seq <= 0 || !proofDigest(head) {
		return errBaselineState
	}
	id, err := uuid.Parse(stream)
	if err != nil || id == uuid.Nil || id.String() != stream {
		return errBaselineState
	}
	v.bind("siem_stream", stream)
	v.bind("audit_chain", []any{seq, head})
	schema, err := accessSchema(ctx, v.dbPath)
	if err != nil {
		return errBaselineState
	}
	v.bind("schema", schema)
	var n int
	if db.QueryRowContext(ctx, "SELECT count(*) FROM nodes").Scan(&n) != nil || n > maxSnapshotFiles {
		return errBaselineState
	}
	status := map[string]string{}
	credentials := map[string][32]byte{}
	if n > 0 {
		registered, err := v.nodes(ctx)
		if err != nil || n != len(registered) {
			return errBaselineState
		}
		for name, r := range registered {
			status[name] = r.status
			credentials[name] = r.credential
			if r.status == "revoked" {
				v.Counts.RevokedNodes++
			}
		}
	}
	v.Counts.Nodes = n
	v.bind("node_status", status)
	v.bind("node_credentials", credentials)
	return v.tables(ctx, db, map[string][]string{
		"node_registration":    {"nodes"},
		"node_key_history":     {"node_evidence_key_history"},
		"policy":               {"policy", "node_policies", "source_rules", "agent_baselines"},
		"evidence_approvals":   {"evidence_access_requests"},
		"workflow_revocations": {"workflow_handoff_revocations"},
		"case_assignments":     {"investigation_case_assignments", "investigation_case_assignment_history"},
		"connectors":           {"connectors"},
	})
}

func (v *baselineView) tables(ctx context.Context, db *sql.DB, groups map[string][]string) error {
	for group, tables := range groups {
		sums := map[string][32]byte{}
		for _, table := range tables {
			sum, err := controlTableDigest(ctx, db, table)
			if err != nil {
				return errBaselineState
			}
			sums[table] = sum
		}
		v.bind(group, sums)
	}
	return nil
}

func (v *baselineView) users(ctx context.Context) error {
	roles, status := map[string]string{}, map[string]string{}
	credentials := map[string][32]byte{}
	if !v.body.NoOperators {
		if v.root == "" && verifySnapshotOperators(ctx, v.cfg) != nil {
			return errBaselineUser
		}
		accounts, err := v.operators(ctx, time.Now().UTC())
		if err != nil || len(accounts) == 0 {
			return errBaselineUser
		}
		v.Counts.Operators = len(accounts)
		for id, r := range accounts {
			roles[id] = r.role
			credentials[id] = r.credential
			// Expiry is a comparison against the observer's clock. The actual
			// signed validity window remains bound by the complete record.
			if r.status == "expired" {
				r.status = "active"
			}
			status[id] = r.status
			if r.status == "suspended" {
				v.Counts.Suspended++
			}
			if r.status == "revoked" {
				v.Counts.RevokedOperators++
			}
		}
		db, err := snapshotDatabase(filepath.Join(v.cfg.StateDir, "operators.db"))
		if err != nil {
			return errBaselineUser
		}
		defer db.Close()
		var other int
		if db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE name NOT GLOB 'sqlite_*' AND
 (type != 'table' OR name NOT IN ('operators','operator_changes'))`).Scan(&other) != nil || other != 0 {
			return errBaselineUser
		}
		if v.tables(ctx, db, map[string][]string{"operator_records": {"operators"}, "operator_history": {"operator_changes"}}) != nil {
			return errBaselineUser
		}
	} else {
		v.bind("operator_records", nil)
		v.bind("operator_history", nil)
	}
	v.bind("operator_grants", roles)
	v.bind("operator_status", status)
	v.bind("operator_credentials", credentials)
	return nil
}

func (v *baselineView) integrations(ctx context.Context) error {
	records := map[string]string{}
	dir := filepath.Join(v.cfg.StateDir, "service-accounts")
	for _, name := range v.names {
		pin, err := v.watch(ctx, filepath.Join(dir, name), 2048)
		if err != nil {
			return errBaselineService
		}
		records[name] = pin
	}
	now := time.Now().UTC()
	reg := serviceaccount.Registry{StateDir: v.cfg.StateDir, AuditKey: v.cfg.AuditKey}
	accounts, err := reg.List(now)
	if err != nil || v.body.NoServices != (len(accounts) == 0) {
		return errBaselineService
	}
	roles, status := map[string]string{}, map[string]string{}
	for _, a := range accounts {
		name := "account-" + a.ID + ".json"
		if records[name] == "" || a.Issued <= 0 || a.Issued > now.Unix() || a.Expires <= a.Issued {
			return errBaselineService
		}
		roles[a.ID] = a.Role
		status[a.ID] = "active"
		if a.Status == "revoked" {
			if records[name+".revoked"] == "" {
				return errBaselineService
			}
			data, err := readUpdateFile(filepath.Join(dir, name+".revoked"), 64)
			if err != nil {
				return errBaselineService
			}
			at, err := time.Parse(time.RFC3339Nano, strings.TrimSuffix(string(data), "\n"))
			if err != nil || at.Unix() < a.Issued || at.After(now) || string(data) != at.UTC().Format(time.RFC3339Nano)+"\n" {
				return errBaselineService
			}
			v.Counts.RevokedServices++
			status[a.ID] = "revoked"
		} else if a.Status != "active" && a.Status != "expired" {
			return errBaselineService
		}
	}
	v.Counts.Services = len(accounts)
	if len(records) != len(accounts)+v.Counts.RevokedServices {
		return errBaselineService
	}
	v.bind("service_grants", roles)
	v.bind("service_status", status)
	v.bind("service_records", records)
	return nil
}
