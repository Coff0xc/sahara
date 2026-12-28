package app

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/serviceaccount"
)

// These transient records never enter a report. All counts compare both
// sides at one instant, including credentials that have already expired.
type accessIdentity struct {
	role, login, status          string
	revision                     int
	issued, expires              int64
	credential, record, evidence [32]byte
}
type accessIdentities map[string]accessIdentity

func (s accessSite) operators(ctx context.Context, now time.Time) (accessIdentities, error) {
	accounts, err := (operator.Registry{StateDir: s.cfg.StateDir, AuditKey: s.cfg.AuditKey}).List(ctx, now)
	if err != nil {
		return nil, errAccessUnknown
	}
	result := accessIdentities{}
	if len(accounts) == 0 {
		return result, nil
	}
	db, err := snapshotDatabase(filepath.Join(s.cfg.StateDir, "operators.db"))
	if err != nil {
		return nil, errAccessUnknown
	}
	defer db.Close()
	for _, a := range accounts {
		var accountMAC, credential string
		// The HMAC and complete history were verified before this lookup.
		const stmt = `SELECT mac,json_array(json_extract(record,'$.digest'),json_extract(record,'$.password_hash')) FROM operators WHERE id=? AND revision=?`
		if db.QueryRowContext(ctx, stmt, a.ID, a.Revision).Scan(&accountMAC, &credential) != nil || a.Issued <= 0 || a.Issued > now.Unix() || a.Expires <= a.Issued {
			return nil, errAccessUnknown
		}
		switch a.Status {
		case "active", "expired", "revoked", "suspended":
		default:
			return nil, errAccessUnknown
		}
		result[a.ID] = accessIdentity{role: a.Role, status: a.Status, login: a.Login, revision: a.Revision, issued: a.Issued, expires: a.Expires,
			credential: sha256.Sum256([]byte(credential)), record: sha256.Sum256([]byte(accountMAC))}
	}
	return result, nil
}

func (s accessSite) services(now time.Time) (accessIdentities, error) {
	reg := serviceaccount.Registry{StateDir: s.cfg.StateDir, AuditKey: s.cfg.AuditKey}
	accounts, err := reg.List(now)
	if err != nil {
		return nil, errAccessUnknown
	}
	files := map[string]string{}
	for _, entry := range s.manifest.Files {
		if snapshotAccount.MatchString(entry.Name) {
			files[entry.Name] = entry.Hash
		}
	}
	result := accessIdentities{}
	for _, a := range accounts {
		name := "control/service-accounts/account-" + a.ID + ".json"
		if files[name] == "" || a.Issued <= 0 || a.Issued > now.Unix() || a.Expires <= a.Issued {
			return nil, errAccessUnknown
		}
		identity := accessIdentity{role: a.Role, status: a.Status, issued: a.Issued, expires: a.Expires, credential: sha256.Sum256([]byte(files[name]))}
		delete(files, name)
		switch a.Status {
		case "active", "expired":
		case "revoked":
			name += ".revoked"
			if files[name] == "" {
				return nil, errAccessUnknown
			}
			raw, err := readUpdateFile(filepath.Join(s.root, filepath.FromSlash(name)), 64)
			if err != nil {
				return nil, errAccessUnknown
			}
			at, err := time.Parse(time.RFC3339Nano, strings.TrimSuffix(string(raw), "\n"))
			if err != nil || at.Unix() < a.Issued || at.After(now) || string(raw) != at.UTC().Format(time.RFC3339Nano)+"\n" {
				return nil, errAccessUnknown
			}
			identity.record = sha256.Sum256(raw)
			delete(files, name)
		default:
			return nil, errAccessUnknown
		}
		result[a.ID] = identity
	}
	if len(files) != 0 {
		return nil, errAccessUnknown
	}
	return result, nil
}

func (s accessSite) nodes(ctx context.Context) (accessIdentities, error) {
	db, err := snapshotDatabase(s.dbPath)
	if err != nil {
		return nil, errAccessUnknown
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, `SELECT id,version,revoked,token_hash,evidence_key,persona_seed FROM nodes`)
	if err != nil {
		return nil, errAccessUnknown
	}
	defer rows.Close()
	result := accessIdentities{}
	for rows.Next() {
		var id, token, evidence, seed string
		var rev, revoked int
		if rows.Scan(&id, &rev, &revoked, &token, &evidence, &seed) != nil || !config.ValidNodeID(id) || rev < 1 || (revoked != 0 && revoked != 1) || len(token) != 64 || len(result) >= maxSnapshotFiles {
			return nil, errAccessUnknown
		}
		if _, err := hex.DecodeString(token); err != nil {
			return nil, errAccessUnknown
		}
		status := "active"
		if revoked == 1 {
			status = "revoked"
		}
		result[id] = accessIdentity{status: status, revision: rev, credential: sha256.Sum256([]byte(token)), evidence: sha256.Sum256([]byte(evidence)), record: sha256.Sum256([]byte(seed))}
	}
	if rows.Err() != nil || len(result) == 0 {
		return nil, errAccessUnknown
	}
	return result, nil
}

func compareAccessIDs(current, restored accessIdentities) accessGroup {
	g := newAccessGroup()
	a, b := len(current), len(restored)
	g.Current, g.Restored = &a, &b
	for id, old := range restored {
		live, present := current[id]
		if !present {
			g.add("restored_only")
			if old.status == "active" {
				g.add("active_without_reference")
			}
			continue
		}
		if live == old {
			continue
		}
		if live.status != old.status {
			g.add("status_changed")
			if live.status == "revoked" {
				g.add("revocation_undone")
			}
			if live.status == "suspended" {
				g.add("suspension_undone")
			}
			if old.status == "active" {
				g.add("inactive_to_active")
			}
		}
		if live.role != old.role {
			g.add("role_changed")
		}
		if live.login != old.login {
			g.add("login_changed")
		}
		if live.issued != old.issued || live.expires != old.expires {
			g.add("validity_changed")
		}
		if live.revision != old.revision {
			g.add("revision_changed")
		}
		if live.credential != old.credential {
			g.add("credential_changed")
		}
		if live.evidence != old.evidence {
			g.add("evidence_key_changed")
		}
		if live.record != old.record {
			g.add("registration_changed")
		}
	}
	for id := range current {
		if _, ok := restored[id]; !ok {
			g.add("current_only")
		}
	}
	return g
}

func compareOwnerAccess(current, restored accessSite) accessGroup {
	g := newAccessGroup()
	if !hmac.Equal([]byte(current.cfg.AdminToken), []byte(restored.cfg.AdminToken)) {
		g.add("admin_changed")
	}
	if !hmac.Equal([]byte(current.cfg.ApproverToken), []byte(restored.cfg.ApproverToken)) {
		g.add("approver_changed")
	}
	if current.cfg.RequireEvidenceApproval != restored.cfg.RequireEvidenceApproval {
		if current.cfg.RequireEvidenceApproval {
			g.add("approval_weakened")
		} else {
			g.add("approval_changed")
		}
	}
	if current.hash("control/.env") != restored.hash("control/.env") {
		g.add("control_config_changed")
	}
	if current.hash("sensor/.env") != restored.hash("sensor/.env") || current.hash("terminal/.env") != restored.hash("terminal/.env") {
		g.add("collector_config_changed")
	}
	return g
}

func compareAccessPolicies(ctx context.Context, current, restored accessSite) accessGroup {
	a, err := snapshotDatabase(current.dbPath)
	if err != nil {
		return unknownAccessGroup()
	}
	defer a.Close()
	b, err := snapshotDatabase(restored.dbPath)
	if err != nil {
		return unknownAccessGroup()
	}
	defer b.Close()
	g := newAccessGroup()
	for _, table := range []string{"policy", "node_policies", "agent_baselines", "source_rules", "evidence_access_requests", "node_evidence_key_history"} {
		left, err := controlTableDigest(ctx, a, table)
		if err != nil {
			return unknownAccessGroup()
		}
		right, err := controlTableDigest(ctx, b, table)
		if err != nil {
			return unknownAccessGroup()
		}
		if left != right {
			g.add(table + "_changed")
		}
	}
	return g
}

func compareAccessState(ctx context.Context, current, restored accessSite, now, created time.Time) accessReport {
	r := unknownAccessReport(now, "")
	r.BackupAt = &created
	r.Status = "matched"
	r.Groups["control"] = compareOwnerAccess(current, restored)
	r.Groups["policies"] = compareAccessPolicies(ctx, current, restored)
	for name, read := range map[string]func(accessSite) (accessIdentities, error){
		"operators": func(s accessSite) (accessIdentities, error) { return s.operators(ctx, now) },
		"services":  func(s accessSite) (accessIdentities, error) { return s.services(now) },
		"nodes":     func(s accessSite) (accessIdentities, error) { return s.nodes(ctx) },
	} {
		left, err := read(current)
		if err != nil {
			continue
		}
		right, err := read(restored)
		if err != nil {
			continue
		}
		g := compareAccessIDs(left, right)
		if name == "nodes" && current.drift {
			g.add("current_node_mismatch")
		}
		if name == "operators" && (current.hash("control/operators.db") == "") != (restored.hash("control/operators.db") == "") {
			g.add("registry_presence_changed")
		}
		r.Groups[name] = g
	}
	for _, group := range r.Groups {
		if group.Status == "unknown" {
			r.Status = "unknown"
			r.Reason = "registry_invalid"
			break
		}
		if group.Status == "changed" {
			r.Status = "changed"
		}
	}
	return r
}
