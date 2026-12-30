package directoryreview

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/go-ldap/ldap/v3"
	"github.com/google/uuid"
)

const (
	LDAPPlanFormat     = "sahara-ldap-review-plan-v1"
	LDAPReceiptFormat  = "sahara-ldap-review-receipt-v1"
	LDAPStatusContract = "application-employeeType-active-disabled-v1"
	MaxLDAPPlan        = 16 << 10
	MaxLDAPCA          = 256 << 10
	MaxLDAPBindSecret  = 1024
	ldapReceiptDomain  = "sahara:ldap-review-receipt:v1\x00"
)

var (
	ldapOperatorID = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	ldapHost       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,252}$`)
	errLDAPPlan    = errors.New("invalid authorized LDAP review plan")
)

// LDAPPlan is an independently signed, single-subject management mapping.
// The LDAP attributes and membership comparison operation are fixed by the
// application contract, not configurable queries.
type LDAPPlan struct {
	Format         string `json:"format"`
	Site           string `json:"site"`
	Issuer         string `json:"issuer"`
	ClientID       string `json:"client_id"`
	OperatorID     string `json:"operator_id"`
	Revision       int    `json:"revision"`
	Role           string `json:"role"`
	Subject        string `json:"sub"`
	Endpoint       string `json:"ldaps_endpoint"`
	CASHA256       string `json:"ca_sha256"`
	ServiceDN      string `json:"service_dn"`
	EntryDN        string `json:"entry_dn"`
	EntryUUID      string `json:"entry_uuid"`
	GroupDN        string `json:"group_dn"`
	GroupUUID      string `json:"group_entry_uuid"`
	StatusContract string `json:"status_contract"`
	ValidFrom      string `json:"valid_from"`
	ValidUntil     string `json:"valid_until"`
}

func ldapDNValue(dec *json.Decoder, dst *string) func() bool {
	return func() bool {
		tok, err := dec.Token()
		v, ok := tok.(string)
		if err != nil || !ok || v == "" || len(v) > 512 || strings.TrimSpace(v) != v {
			return false
		}
		for _, c := range v {
			if c < 0x20 || c > 0x7e {
				return false
			}
		}
		*dst = v
		return true
	}
}

func ldapSHA(raw string) bool {
	decoded, err := hex.DecodeString(raw)
	return err == nil && len(decoded) == sha256.Size && hex.EncodeToString(decoded) == raw
}

func ldapUUID(raw string) bool {
	id, err := uuid.Parse(raw)
	return err == nil && id != uuid.Nil && id.String() == raw
}

func ldapEndpointHost(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "ldaps" || u.User != nil || u.Host == "" || u.Path != "" || u.RawPath != "" ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.String() != raw {
		return "", false
	}
	host, rawPort, err := net.SplitHostPort(u.Host)
	port, portErr := strconv.Atoi(rawPort)
	if err != nil || portErr != nil || port < 1 || port > 65535 || strconv.Itoa(port) != rawPort ||
		(net.ParseIP(host) == nil && !ldapHost.MatchString(host)) {
		return "", false
	}
	return host, true
}

func parseLDAPPlan(raw []byte) (LDAPPlan, error) {
	var p LDAPPlan
	if len(raw) == 0 || len(raw) > MaxLDAPPlan || !utf8.Valid(raw) {
		return p, errLDAPPlan
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if !object(d, map[string]func() bool{
		"format":      ascii(d, &p.Format, len(LDAPPlanFormat)),
		"site":        ascii(d, &p.Site, 512),
		"issuer":      ascii(d, &p.Issuer, 1024),
		"client_id":   ascii(d, &p.ClientID, 256),
		"operator_id": ascii(d, &p.OperatorID, 32),
		"revision": func() bool {
			tok, err := d.Token()
			n, ok := tok.(json.Number)
			if err != nil || !ok {
				return false
			}
			p.Revision, err = strconv.Atoi(n.String())
			return err == nil && p.Revision > 0 && p.Revision <= operator.MaxRevisions && strconv.Itoa(p.Revision) == n.String()
		},
		"role":             ascii(d, &p.Role, 32),
		"sub":              ascii(d, &p.Subject, 255),
		"ldaps_endpoint":   ascii(d, &p.Endpoint, 512),
		"ca_sha256":        ascii(d, &p.CASHA256, 64),
		"service_dn":       ldapDNValue(d, &p.ServiceDN),
		"entry_dn":         ldapDNValue(d, &p.EntryDN),
		"entry_uuid":       ascii(d, &p.EntryUUID, 36),
		"group_dn":         ldapDNValue(d, &p.GroupDN),
		"group_entry_uuid": ascii(d, &p.GroupUUID, 36),
		"status_contract":  ascii(d, &p.StatusContract, len(LDAPStatusContract)),
		"valid_from":       ascii(d, &p.ValidFrom, 20),
		"valid_until":      ascii(d, &p.ValidUntil, 20),
	}) || p.Format != LDAPPlanFormat || !ldapOperatorID.MatchString(p.OperatorID) || !operator.ValidRole(p.Role) ||
		!strings.HasPrefix(p.Issuer, "https://") || p.Issuer == "https://" || !ldapSHA(p.CASHA256) ||
		!ldapUUID(p.EntryUUID) || !ldapUUID(p.GroupUUID) || p.EntryUUID == p.GroupUUID || p.StatusContract != LDAPStatusContract {
		return LDAPPlan{}, errLDAPPlan
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return LDAPPlan{}, errLDAPPlan
	}
	if _, err := enterprise.ParseBinding(p.Site); err != nil {
		return LDAPPlan{}, errLDAPPlan
	}
	if _, ok := ldapEndpointHost(p.Endpoint); !ok {
		return LDAPPlan{}, errLDAPPlan
	}
	serviceDN, serviceErr := ldap.ParseDN(p.ServiceDN)
	entryDN, entryErr := ldap.ParseDN(p.EntryDN)
	groupDN, groupErr := ldap.ParseDN(p.GroupDN)
	if serviceErr != nil || entryErr != nil || groupErr != nil || len(serviceDN.RDNs) == 0 || len(entryDN.RDNs) == 0 || len(groupDN.RDNs) == 0 ||
		serviceDN.EqualFold(entryDN) || serviceDN.EqualFold(groupDN) || entryDN.EqualFold(groupDN) {
		return LDAPPlan{}, errLDAPPlan
	}
	from, fromOK := utc(p.ValidFrom)
	until, untilOK := utc(p.ValidUntil)
	if !fromOK || !untilOK || !from.Before(until) || until.Sub(from) > 24*time.Hour {
		return LDAPPlan{}, errLDAPPlan
	}
	return p, nil
}

// The directory officer signs the exact private plan, independently of the
// service bind secret. A separate pinned public key is required.
func verifyLDAPReceipt(raw, plan []byte, site string, public ed25519.PublicKey, now, from, until time.Time) (time.Time, bool) {
	if len(raw) == 0 || len(raw) > MaxReceipt || len(public) != ed25519.PublicKeySize {
		return time.Time{}, false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	var format, audience, digest, approved, signature string
	if !object(d, map[string]func() bool{
		"format":      ascii(d, &format, len(LDAPReceiptFormat)),
		"site":        ascii(d, &audience, 512),
		"plan_sha256": ascii(d, &digest, 64),
		"approved_at": ascii(d, &approved, 20),
		"signature":   ascii(d, &signature, 128),
	}) || format != LDAPReceiptFormat || audience != site {
		return time.Time{}, false
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return time.Time{}, false
	}
	planDigest := sha256.Sum256(plan)
	approvedAt, valid := utc(approved)
	if digest != hex.EncodeToString(planDigest[:]) || !valid || approvedAt.Before(from) || approvedAt.After(now) || !approvedAt.Before(until) {
		return time.Time{}, false
	}
	body, err := canonical.Marshal(map[string]string{"format": format, "site": audience, "plan_sha256": digest, "approved_at": approved})
	sig, sigErr := hex.DecodeString(signature)
	return approvedAt, err == nil && sigErr == nil && hex.EncodeToString(sig) == signature && ed25519.Verify(public, append([]byte(ldapReceiptDomain), body...), sig)
}
