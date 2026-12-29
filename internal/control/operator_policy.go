package control

import (
	"context"
	"crypto/hmac"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/sourcecontext"
	"github.com/Coff0xc/sahara/internal/staffsso"
	"github.com/Coff0xc/sahara/internal/store"
)

const operatorLoginPolicy = "operator_login_policy"

var (
	errLoginPolicy      = errors.New("cannot verify the organization's login policy, operator registry or control audit")
	errLoginOmitted     = errors.New("organization login was mandatory here: restore TRAP_REQUIRE_OPERATOR_OIDC=true or explicitly set false while stopped to recover local access")
	errLoginUnverified  = errors.New("organization login requires an active OIDC administrator with a successful sign-in using the current grant and provider settings; run operator oidc-check")
	errLoginCertificate = errors.New("organization login requires a current HTTPS certificate for the configured console origin")
)

// OperatorCheck contains counts only. A verified grant proves an earlier
// completed login, not current availability of the external provider.
type OperatorCheck struct {
	ProfileChecked     bool `json:"profile_checked"`
	Required           bool `json:"required"`
	PreviouslyRequired bool `json:"previously_required"`
	Administrators     int  `json:"active_oidc_administrators"`
	Verified           int  `json:"verified_administrators"`
	Expiring           int  `json:"verified_admins_expiring_within_72h"`
	Approvers          int  `json:"verified_approvers"`
	Evidence           int  `json:"verified_evidence"`
	Ready              bool `json:"ready"`
}

func operatorOriginTLS(sso *staffsso.Client, cfg *tls.Config, window certificateWindow) error {
	if cfg == nil || len(cfg.Certificates) == 0 || len(cfg.Certificates[0].Certificate) == 0 || sso == nil {
		return errLoginCertificate
	}
	leaf := cfg.Certificates[0].Leaf
	if leaf == nil {
		var err error
		leaf, err = x509.ParseCertificate(cfg.Certificates[0].Certificate[0])
		if err != nil {
			return errLoginCertificate
		}
	}
	origin, err := url.Parse(sso.Origin())
	now := time.Now()
	if err != nil || now.Before(window.start) || !now.Before(window.end) ||
		leaf.VerifyHostname(origin.Hostname()) != nil {
		return errLoginCertificate
	}
	return nil
}

// CheckOperatorLogin is used by the offline command with a private, quiet,
// read-only database. No provider endpoints are contacted.
func CheckOperatorLogin(ctx context.Context, cfg config.Config, db *sql.DB) (OperatorCheck, error) {
	if cfg.NodeID != "" || sourcecontext.Managed(cfg.StateDir) {
		return OperatorCheck{}, staffsso.ErrSettings
	}
	settings, err := staffsso.Load(cfg.OperatorOIDCFile)
	if err != nil {
		return OperatorCheck{}, err
	}
	client := staffsso.New(settings)
	cert, window, err := controlTLS(cfg.ControlTLSCert, cfg.ControlTLSKey)
	if err != nil || operatorOriginTLS(client, cert, window) != nil {
		return OperatorCheck{}, errLoginCertificate
	}
	s := Server{Config: cfg, Store: &store.Store{DB: db, AuditKey: []byte(cfg.AuditKey)}, sso: client}
	return s.checkOperatorLogin(ctx, true)
}

// A persisted transition prevents a missing flag or a missing OIDC profile
// from silently re-enabling local accounts. No transition is written on a
// legacy center or by the preflight command.
func (s *Server) applyOperatorLogin(ctx context.Context) error {
	check, err := s.checkOperatorLogin(ctx, false)
	if err != nil {
		return err
	}
	if err = s.applyEnterprisePolicy(ctx); err != nil || check.Required == check.PreviouslyRequired {
		return err
	}
	return s.Store.Write(ctx, func(tx *sql.Tx) error {
		return s.Store.Audit(ctx, tx, operatorLoginPolicy, map[string]any{"required": check.Required})
	})
}

func (s *Server) checkOperatorLogin(ctx context.Context, preflight bool) (OperatorCheck, error) {
	check := OperatorCheck{Required: s.Config.RequireOperatorOIDC, ProfileChecked: s.sso != nil}
	tx, err := s.Store.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return check, errLoginPolicy
	}
	defer tx.Rollback()
	var raw string
	err = tx.QueryRowContext(ctx, "SELECT detail FROM audit WHERE action=? ORDER BY id DESC LIMIT 1", operatorLoginPolicy).Scan(&raw)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if !check.Required && !preflight {
			return check, nil
		}
	case err != nil:
		return check, errLoginPolicy
	default:
		var policy struct {
			Required *bool `json:"required"`
		}
		if json.Unmarshal([]byte(raw), &policy) != nil || policy.Required == nil {
			return check, errLoginPolicy
		}
		check.PreviouslyRequired = *policy.Required
	}
	if ok, err := s.Store.VerifyAuditTransaction(ctx, tx); err != nil || !ok {
		return check, errLoginPolicy
	}
	if check.PreviouslyRequired && !check.Required && !s.Config.RequireOperatorOIDCSet {
		return check, errLoginOmitted
	}
	if !preflight && !check.Required {
		return check, nil
	}
	if s.sso == nil || s.Config.NodeID != "" || sourcecontext.Managed(s.Config.StateDir) {
		return check, staffsso.ErrSettings
	}
	if err := s.countVerifiedLogins(ctx, tx, &check); err != nil {
		return check, errLoginPolicy
	}
	if check.Verified == 0 {
		return check, errLoginUnverified
	}
	check.Ready = true
	return check, nil
}

// The audit chain is already verified in this transaction. Count a grant
// once, and only if its current signed revision and provider match a real
// interactive sign-in. Neither a session refresh nor an enrollment qualifies.
func (s *Server) countVerifiedLogins(ctx context.Context, tx *sql.Tx, check *OperatorCheck) error {
	registry, profile := s.operatorRegistry(), s.sso.LoginProfile()
	grants, err := registry.ActiveLogins(ctx, profile, time.Now())
	if err != nil {
		return err
	}
	pending := make(map[string]operator.LoginGrant)
	for _, g := range grants {
		switch g.Role {
		case operator.Administrator:
			check.Administrators++
		case operator.Approver, operator.Evidence:
		default:
			continue
		}
		pending["operator:"+g.ID] = g
	}
	rows, err := tx.QueryContext(ctx, "SELECT detail FROM audit WHERE action='operator_sso_login' ORDER BY id DESC")
	if err != nil {
		return err
	}
	defer rows.Close()
	var verified []operator.LoginGrant
	for len(pending) > 0 && rows.Next() {
		var raw string
		var detail struct {
			Actor   string `json:"actor"`
			Role    string `json:"actor_role"`
			Binding string `json:"login_grant"`
		}
		if rows.Scan(&raw) != nil || json.Unmarshal([]byte(raw), &detail) != nil {
			return errLoginPolicy
		}
		if grant, ok := pending[detail.Actor]; ok && grant.Role == detail.Role &&
			hmac.Equal([]byte(grant.Binding), []byte(detail.Binding)) {
			verified = append(verified, grant)
			delete(pending, detail.Actor)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, grant := range verified {
		now := time.Now()
		binding, err := registry.LoginBinding(ctx, grant.Account, profile, now)
		if errors.Is(err, operator.ErrInvalid) {
			continue
		}
		if err != nil || !hmac.Equal([]byte(grant.Binding), []byte(binding)) {
			return errLoginPolicy
		}
		switch grant.Role {
		case operator.Administrator:
			check.Verified++
			if time.Unix(grant.Expires, 0).Sub(now) <= 72*time.Hour {
				check.Expiring++
			}
		case operator.Approver:
			check.Approvers++
		case operator.Evidence:
			check.Evidence++
		}
	}
	return nil
}
