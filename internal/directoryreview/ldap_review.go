package directoryreview

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"net"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/go-ldap/ldap/v3"
	"github.com/google/uuid"
)

const LDAPReviewFormat = "sahara-ldap-review-v1"

type LDAPInputs struct {
	Plan, Receipt, CA, Secret []byte
	Pin, Site                 string
	PublicKey                 ed25519.PublicKey
}

// LDAPReport deliberately has no whole-directory counters and exposes none
// of the plan's subject, DN, endpoint, UUID, credential or certificate data.
type LDAPReport struct {
	Format               string    `json:"format"`
	Scope                string    `json:"scope"`
	Status               string    `json:"status"`
	Reason               string    `json:"reason,omitempty"`
	CheckedAt            time.Time `json:"checked_at"`
	PlanDigestMatched    bool      `json:"plan_sha256_matched"`
	MappingVerified      bool      `json:"mapping_receipt_verified"`
	LocalGrantStatus     string    `json:"local_grant_status"`
	LocalBindingMatched  bool      `json:"local_binding_matched"`
	TLSVerified          bool      `json:"tls_verified"`
	ServiceAuthenticated bool      `json:"service_authenticated"`
	ObjectIdentity       string    `json:"object_identity"`
	DeclaredState        string    `json:"declared_application_state"`
	GroupIdentity        string    `json:"group_identity"`
	Membership           string    `json:"fixed_role_group_membership"`
	ExpiryStatus         string    `json:"directory_expiry_status"`
	UserLoginVerified    bool      `json:"ldap_user_login_verified"`
	until                time.Time
}

func UnknownLDAP(now time.Time, reason string) LDAPReport {
	return LDAPReport{Format: LDAPReviewFormat, Scope: "one_approved_subject", Status: "unknown", Reason: reason,
		CheckedAt: now.UTC(), LocalGrantStatus: "unknown", ObjectIdentity: "unknown", DeclaredState: "unknown",
		GroupIdentity: "unknown", Membership: "unknown", ExpiryStatus: "not_checked"}
}

func (r LDAPReport) Finish(now time.Time) LDAPReport {
	if r.MappingVerified && (now.Before(r.CheckedAt) || !now.Before(r.until)) {
		return UnknownLDAP(now, "time_changed")
	}
	return r
}

func ldapCA(raw []byte) (*x509.CertPool, bool) {
	if len(raw) == 0 || len(raw) > MaxLDAPCA {
		return nil, false
	}
	roots := x509.NewCertPool()
	count := 0
	for remaining := bytes.TrimSpace(raw); len(remaining) > 0; {
		if !bytes.HasPrefix(remaining, []byte("-----BEGIN CERTIFICATE-----")) {
			return nil, false
		}
		block, rest := pem.Decode(remaining)
		if block == nil || block.Type != "CERTIFICATE" || len(block.Headers) != 0 {
			return nil, false
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil || !cert.BasicConstraintsValid || !cert.IsCA {
			return nil, false
		}
		roots.AddCert(cert)
		count++
		remaining = bytes.TrimSpace(rest)
	}
	return roots, count != 0
}

// EvaluateLDAP checks approval and current local authorization before any
// directory access. The LDAP service can only return the fixed approved
// object's stable ID and application status, followed by fixed group Compare.
func (s Scope) EvaluateLDAP(ctx context.Context, input LDAPInputs, now time.Time) LDAPReport {
	r := UnknownLDAP(now, "invalid_scope")
	if ctx.Err() != nil || s.MaxAge < time.Minute || s.MaxAge > 24*time.Hour || s.MaxAge%time.Second != 0 {
		return r
	}
	digest := sha256.Sum256(input.Plan)
	if hex.EncodeToString(digest[:]) != input.Pin {
		r.Reason = "digest_mismatch"
		return r
	}
	r.PlanDigestMatched = true
	p, err := parseLDAPPlan(input.Plan)
	if err != nil || p.Site != input.Site || p.Issuer != s.Issuer || p.ClientID != s.ClientID {
		r.Reason = "plan_invalid"
		return r
	}
	from, _ := utc(p.ValidFrom)
	until, _ := utc(p.ValidUntil)
	approved, valid := verifyLDAPReceipt(input.Receipt, input.Plan, input.Site, input.PublicKey, now, from, until)
	if !valid || now.Before(from) || !now.Before(until) || !now.Before(approved.Add(s.MaxAge)) {
		r.Reason = "receipt_invalid_or_stale"
		return r
	}
	r.MappingVerified = true
	r.until = until
	if freshness := approved.Add(s.MaxAge); freshness.Before(r.until) {
		r.until = freshness
	}
	caDigest := sha256.Sum256(input.CA)
	roots, valid := ldapCA(input.CA)
	if !valid || hex.EncodeToString(caDigest[:]) != p.CASHA256 || len(input.Secret) == 0 || len(input.Secret) > MaxLDAPBindSecret ||
		!utf8.Valid(input.Secret) || bytes.ContainsAny(input.Secret, "\x00\r\n") {
		r.Reason = "trust_material_invalid"
		return r
	}
	accounts, err := s.Registry.List(ctx, now)
	if err != nil {
		r.Reason = "registry_unavailable"
		return r
	}
	var local operator.Account
	for _, account := range accounts {
		if account.ID == p.OperatorID {
			local = account
			r.LocalGrantStatus = account.Status
			break
		}
	}
	if local.Login != operator.OIDC || local.Status != "active" || local.Revision != p.Revision || local.Role != p.Role {
		r.Reason = "local_authority_changed"
		return r
	}
	account, err := s.Registry.FederatedAccount(ctx, operator.Identity{Issuer: s.Issuer, ClientID: s.ClientID, Subject: p.Subject}, now)
	if err != nil || account != local {
		r.Reason = "local_binding_unconfirmed"
		return r
	}
	r.LocalBindingMatched = true
	if expiration := time.Unix(local.Expires, 0); expiration.Before(r.until) {
		r.until = expiration
	}
	if !time.Now().Before(r.until) || ctx.Err() != nil {
		return UnknownLDAP(now, "time_changed")
	}
	check, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return readApprovedLDAP(check, p, roots, input.Secret, r)
}

func readApprovedLDAP(ctx context.Context, p LDAPPlan, roots *x509.CertPool, secret []byte, report LDAPReport) LDAPReport {
	host, valid := ldapEndpointHost(p.Endpoint)
	if !valid || ctx.Err() != nil {
		report.Reason = "plan_invalid"
		return report
	}
	tlsConfig := &tls.Config{RootCAs: roots, ServerName: host, MinVersion: tls.VersionTLS12}
	conn, err := ldap.DialURL(p.Endpoint, ldap.DialWithTLSConfig(tlsConfig), ldap.DialWithDialer(&net.Dialer{Timeout: 4 * time.Second}))
	if err != nil {
		report.Reason = "ldaps_unavailable"
		return report
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	state, secure := conn.TLSConnectionState()
	if !secure || len(state.VerifiedChains) == 0 || ctx.Err() != nil {
		report.Reason = "ldaps_unavailable"
		return report
	}
	report.TLSVerified = true
	conn.SetTimeout(3 * time.Second)
	if err := conn.Bind(p.ServiceDN, string(secret)); err != nil {
		report.Reason = "service_authentication_failed"
		return report
	}
	report.ServiceAuthenticated = true
	request := ldap.NewSearchRequest(p.EntryDN, ldap.ScopeBaseObject, ldap.NeverDerefAliases, 1, 3, false,
		"(objectClass=*)", []string{"entryUUID", "employeeType"}, nil)
	request.EnforceSizeLimit = true
	answer, err := conn.Search(request)
	if err != nil || answer == nil || len(answer.Referrals) != 0 || len(answer.Entries) != 1 {
		report.Reason = "object_unavailable"
		return report
	}
	entry := answer.Entries[0]
	actualDN, err := ldap.ParseDN(entry.DN)
	approvedDN, _ := ldap.ParseDN(p.EntryDN)
	var objectID, stateValues []string
	for _, attr := range entry.Attributes {
		switch {
		case strings.EqualFold(attr.Name, "entryUUID"):
			objectID = append(objectID, attr.Values...)
		case strings.EqualFold(attr.Name, "employeeType"):
			stateValues = append(stateValues, attr.Values...)
		default:
			report.Reason = "object_unavailable"
			return report
		}
	}
	if err != nil || !approvedDN.EqualFold(actualDN) || len(objectID) != 1 {
		report.Reason = "object_identity_unconfirmed"
		return report
	}
	parsed, err := uuid.Parse(objectID[0])
	if err != nil || parsed.String() != p.EntryUUID {
		report.ObjectIdentity = "mismatch"
		report.Reason = "object_identity_unconfirmed"
		return report
	}
	report.ObjectIdentity = "matched"
	if len(stateValues) == 1 {
		switch stateValues[0] {
		case "active":
			report.DeclaredState = "enabled_claim"
		case "disabled":
			report.DeclaredState = "disabled_claim"
		}
	}
	group, err := conn.Compare(p.GroupDN, "entryUUID", p.GroupUUID)
	if err != nil {
		report.Reason = "group_unavailable"
		return report
	}
	if !group {
		report.GroupIdentity = "mismatch"
		report.Reason = "group_identity_unconfirmed"
		return report
	}
	report.GroupIdentity = "matched"
	member, err := conn.Compare(p.GroupDN, "member", p.EntryDN)
	if err != nil || ctx.Err() != nil {
		report.Reason = "group_unavailable"
		return report
	}
	if member {
		report.Membership = "matched"
	} else {
		report.Membership = "mismatch"
	}
	if report.DeclaredState == "unknown" {
		report.Reason = "application_state_unknown"
	} else if report.DeclaredState == "disabled_claim" || !member {
		report.Status, report.Reason = "review_required", "application_authority_differs"
	} else {
		report.Status, report.Reason = "matched", ""
	}
	return report
}
