package app

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"maps"
	"math/big"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/directoryreview"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/google/uuid"
)

type ldapReviewTarget struct {
	DN   string `json:"dn"`
	UUID string `json:"uuid"`
}

type ldapReviewService struct {
	Endpoint string                      `json:"endpoint"`
	CA       string                      `json:"ca"`
	Secret   string                      `json:"secret"`
	BindDN   string                      `json:"bind_dn"`
	Group    ldapReviewTarget            `json:"group"`
	Targets  map[string]ldapReviewTarget `json:"targets"`
}

func ldapTestCA(t *testing.T) []byte {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(private)
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	raw, err := x509.CreateCertificate(rand.Reader, cert, cert, public, private)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw})
}

func ldapTestPlan(ca []byte, service ldapReviewService, target ldapReviewTarget) directoryreview.LDAPPlan {
	now := time.Now().UTC().Truncate(time.Second)
	digest := sha256.Sum256(ca)
	return directoryreview.LDAPPlan{Format: directoryreview.LDAPPlanFormat, Site: organizationReviewSite,
		Issuer: "https://identity.example.invalid", ClientID: "only-this-client", OperatorID: organizationReviewID,
		Revision: 1, Role: operator.Auditor, Subject: organizationReviewSub, Endpoint: service.Endpoint, CASHA256: hex.EncodeToString(digest[:]),
		ServiceDN: service.BindDN, EntryDN: target.DN, EntryUUID: target.UUID, GroupDN: service.Group.DN, GroupUUID: service.Group.UUID,
		StatusContract: directoryreview.LDAPStatusContract, ValidFrom: now.Add(-time.Minute).Format(time.RFC3339), ValidUntil: now.Add(time.Hour).Format(time.RFC3339)}
}

// Use an independently generated directory officer signature and actual
// production CLI input files. Verify the private site and inputs do not change.
func runLDAPReviewTest(t *testing.T, f directoryFixture, plan directoryreview.LDAPPlan, ca, secret []byte, validSignature bool, want error) directoryreview.LDAPReport {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(private)
	raw, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(raw)
	pin := hex.EncodeToString(digest[:])
	approved := time.Now().UTC().Truncate(time.Second).Format(time.RFC3339)
	body := map[string]string{"format": directoryreview.LDAPReceiptFormat, "site": plan.Site, "plan_sha256": pin, "approved_at": approved}
	signed, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	signature := ed25519.Sign(private, append([]byte("sahara:ldap-review-receipt:v1\x00"), signed...))
	if !validSignature {
		signature[0] ^= 1
	}
	body["signature"] = hex.EncodeToString(signature)
	receipt, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	stem := uuid.NewString()
	planFile := filepath.Join(f.folder, stem+".ldap-map.json")
	receiptFile := filepath.Join(f.folder, stem+".receipt.json")
	caFile := filepath.Join(f.folder, stem+".pem")
	secretFile := filepath.Join(f.folder, stem+".key")
	for path, material := range map[string][]byte{planFile: raw, receiptFile: receipt, caFile: ca, secretFile: secret} {
		if err := privatefile.WriteExclusive(path, material); err != nil {
			t.Fatal("prepare private fixture", err)
		}
	}
	site, cfg, inputs := storageFiles(t, f.root), storageFiles(t, f.pki), storageFiles(t, f.folder)
	var out, diagnostic bytes.Buffer
	args := []string{"directory-review", "--state-dir", f.root, "--ldap-map", planFile, "--sha256", pin,
		"--receipt", receiptFile, "--receipt-key", hex.EncodeToString(public), "--ldap-ca", caFile, "--ldap-bind-secret", secretFile, "--json"}
	if binary := os.Getenv("SAHARA_LDAP_TEST_BINARY"); binary != "" && want == nil {
		command := exec.CommandContext(t.Context(), binary, args...)
		command.Stdout, command.Stderr = &out, &diagnostic
		err = command.Run()
	} else {
		err = Run(t.Context(), args, &out, &diagnostic)
	}
	if !errors.Is(err, want) {
		var rejected directoryreview.LDAPReport
		_ = json.Unmarshal(out.Bytes(), &rejected)
		t.Fatal("unexpected LDAP review result", err, rejected.Reason)
	}
	if !maps.Equal(site, storageFiles(t, f.root)) || !maps.Equal(cfg, storageFiles(t, f.pki)) || !maps.Equal(inputs, storageFiles(t, f.folder)) {
		t.Fatal("LDAP review changed protected inputs")
	}
	var report directoryreview.LDAPReport
	if json.Unmarshal(out.Bytes(), &report) != nil || report.Format != directoryreview.LDAPReviewFormat ||
		report.Scope != "one_approved_subject" || report.ExpiryStatus != "not_checked" || report.UserLoginVerified {
		t.Fatal("invalid scoped LDAP report")
	}
	shared := out.String() + diagnostic.String()
	for _, privateField := range []string{plan.OperatorID, plan.Subject, plan.EntryUUID, plan.GroupUUID, plan.Endpoint, plan.ServiceDN, plan.EntryDN,
		plan.GroupDN, plan.CASHA256, string(secret), planFile, receiptFile, caFile, secretFile, pin, f.root, f.audit} {
		if privateField != "" && strings.Contains(shared, privateField) {
			t.Fatal("private LDAP material in shared report")
		}
	}
	if strings.Contains(shared, `"active_oidc"`) || strings.Contains(shared, `"rows"`) {
		t.Fatal("single-subject observation presented as full-directory coverage")
	}
	return report
}

func TestDirectoryLDAPBeforeConnection(t *testing.T) {
	f := testDirectoryReviewForSite(t, organizationReviewSite)
	ca := ldapTestCA(t)
	secret := []byte("synthetic-service-only")
	// A plain local connection tripwire is never used as a directory or a
	// substitute for the real LDAPS test. Rejected authorization must not dial.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	var connections atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			connections.Add(1)
			_ = conn.Close()
		}
	}()
	service := ldapReviewService{Endpoint: "ldaps://" + listener.Addr().String(), BindDN: "uid=reader,dc=synthetic,dc=test",
		Group: ldapReviewTarget{DN: "cn=auditors,dc=synthetic,dc=test", UUID: uuid.NewString()}}
	target := ldapReviewTarget{DN: "uid=employee,dc=synthetic,dc=test", UUID: uuid.NewString()}
	base := ldapTestPlan(ca, service, target)
	for name, mutate := range map[string]func(*directoryreview.LDAPPlan){
		"non_tls":             func(p *directoryreview.LDAPPlan) { p.Endpoint = "ldap://127.0.0.1:1" },
		"endpoint_query":      func(p *directoryreview.LDAPPlan) { p.Endpoint += "?unexpected=1" },
		"unapproved_role":     func(p *directoryreview.LDAPPlan) { p.Role = operator.Analyst },
		"unapproved_revision": func(p *directoryreview.LDAPPlan) { p.Revision++ },
		"unapproved_subject":  func(p *directoryreview.LDAPPlan) { p.Subject = "different-synthetic-subject" },
		"site_mismatch":       func(p *directoryreview.LDAPPlan) { p.Site = "other/region/site/region" },
		"expired": func(p *directoryreview.LDAPPlan) {
			p.ValidFrom = time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
			p.ValidUntil = time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)
		},
	} {
		t.Run(name, func(t *testing.T) {
			plan := base
			mutate(&plan)
			r := runLDAPReviewTest(t, f, plan, ca, secret, true, errDirectoryUnknown)
			if r.Status != "unknown" || r.TLSVerified || r.ServiceAuthenticated || r.ObjectIdentity != "unknown" {
				t.Fatal("rejected plan proceeded toward a directory observation", r)
			}
		})
	}
	r := runLDAPReviewTest(t, f, base, ca, secret, false, errDirectoryUnknown)
	if r.MappingVerified || r.TLSVerified || r.Reason != "receipt_invalid_or_stale" {
		t.Fatal("invalid signature proceeded", r)
	}
	r = runLDAPReviewTest(t, f, base, ldapTestCA(t), secret, true, errDirectoryUnknown)
	if !r.MappingVerified || r.TLSVerified || r.Reason != "trust_material_invalid" {
		t.Fatal("unapproved CA proceeded", r)
	}
	registry := operator.Registry{StateDir: f.root, AuditKey: f.audit}
	if _, err := registry.Apply(t.Context(), operator.Mutation{ID: organizationReviewID, Action: "suspend", Revision: 1}, time.Now()); err != nil {
		t.Fatal("fixture authorized suspension", err)
	}
	r = runLDAPReviewTest(t, f, base, ca, secret, true, errDirectoryUnknown)
	if r.LocalGrantStatus != "suspended" || r.TLSVerified || r.LocalBindingMatched {
		t.Fatal("suspended authorization proceeded", r)
	}
	_ = listener.Close()
	<-done
	if connections.Load() != 0 {
		t.Fatal("invalid local or independent authority attempted a directory connection")
	}
}

func TestDirectoryLDAPRealLoopback(t *testing.T) {
	fixturePath := os.Getenv("SAHARA_LDAP_TEST_FIXTURE")
	if fixturePath == "" {
		t.Skip("requires disposable real OpenLDAP LDAPS fixture")
	}
	raw, err := os.ReadFile(fixturePath)
	var service ldapReviewService
	if err != nil || json.Unmarshal(raw, &service) != nil {
		t.Fatal("invalid real fixture")
	}
	endpoint, err := url.Parse(service.Endpoint)
	if err != nil || endpoint.Scheme != "ldaps" || net.ParseIP(endpoint.Hostname()) == nil || !net.ParseIP(endpoint.Hostname()).IsLoopback() {
		t.Fatal("real fixture must use literal loopback LDAPS")
	}
	ca, caErr := os.ReadFile(service.CA)
	secret, secretErr := os.ReadFile(service.Secret)
	if caErr != nil || secretErr != nil {
		t.Fatal("missing real fixture trust files")
	}
	defer clear(secret)
	f := testDirectoryReviewForSite(t, organizationReviewSite)
	plan := ldapTestPlan(ca, service, service.Targets["active"])
	r := runLDAPReviewTest(t, f, plan, ca, secret, true, nil)
	if r.Status != "matched" || !r.MappingVerified || !r.LocalBindingMatched || !r.TLSVerified || !r.ServiceAuthenticated ||
		r.ObjectIdentity != "matched" || r.DeclaredState != "enabled_claim" || r.GroupIdentity != "matched" || r.Membership != "matched" {
		t.Fatal("real directory result disagrees with independent fixture", r)
	}
	t.Log("real LDAPS service authentication, fixed stable object and fixed group Compare verified")
	for _, item := range []struct {
		name, state, membership string
		want                    error
	}{
		{"disabled", "disabled_claim", "matched", errDirectoryChanged},
		{"nonmember", "enabled_claim", "mismatch", errDirectoryChanged},
		{"unknown", "unknown", "matched", errDirectoryUnknown},
	} {
		p := ldapTestPlan(ca, service, service.Targets[item.name])
		r := runLDAPReviewTest(t, f, p, ca, secret, true, item.want)
		if !r.TLSVerified || !r.ServiceAuthenticated || r.ObjectIdentity != "matched" || r.DeclaredState != item.state || r.Membership != item.membership {
			t.Fatal("incorrect real directory state", item.name, r)
		}
	}
	wrongCA := ldapTestCA(t)
	p := ldapTestPlan(wrongCA, service, service.Targets["active"])
	r = runLDAPReviewTest(t, f, p, wrongCA, secret, true, errDirectoryUnknown)
	if r.TLSVerified || r.ServiceAuthenticated || r.Reason != "ldaps_unavailable" {
		t.Fatal("untrusted peer accepted", r)
	}
	r = runLDAPReviewTest(t, f, plan, ca, []byte("incorrect-synthetic-service-secret"), true, errDirectoryUnknown)
	if !r.TLSVerified || r.ServiceAuthenticated || r.Reason != "service_authentication_failed" {
		t.Fatal("invalid service credential accepted", r)
	}
	p = plan
	p.EntryUUID = uuid.NewString()
	r = runLDAPReviewTest(t, f, p, ca, secret, true, errDirectoryUnknown)
	if !r.ServiceAuthenticated || r.ObjectIdentity != "mismatch" || r.GroupIdentity != "unknown" {
		t.Fatal("wrong stable object conferred proof", r)
	}
	p = plan
	p.GroupDN = "cn=missing-fixture-group,dc=sahara,dc=test"
	p.GroupUUID = uuid.NewString()
	r = runLDAPReviewTest(t, f, p, ca, secret, true, errDirectoryUnknown)
	if r.ObjectIdentity != "matched" || r.GroupIdentity != "unknown" || r.Membership != "unknown" {
		t.Fatal("missing group conferred a membership decision", r)
	}
	p = plan
	p.GroupUUID = uuid.NewString()
	r = runLDAPReviewTest(t, f, p, ca, secret, true, errDirectoryUnknown)
	if r.ObjectIdentity != "matched" || r.GroupIdentity != "mismatch" || r.Membership != "unknown" {
		t.Fatal("different stable group conferred a membership decision", r)
	}
	p = ldapTestPlan(ca, service, service.Targets["unreadable"])
	r = runLDAPReviewTest(t, f, p, ca, secret, true, errDirectoryUnknown)
	if !r.ServiceAuthenticated || r.ObjectIdentity != "unknown" || r.Membership != "unknown" {
		t.Fatal("inaccessible object conferred an identity", r)
	}
	registry := operator.Registry{StateDir: f.root, AuditKey: f.audit}
	identity := operator.Identity{Issuer: plan.Issuer, ClientID: plan.ClientID, Subject: plan.Subject}
	if _, err := registry.FederatedAccount(t.Context(), identity, time.Now()); err != nil {
		t.Fatal("directory claims changed existing local authorization", err)
	}
	if _, err := registry.Apply(t.Context(), operator.Mutation{ID: plan.OperatorID, Action: "suspend", Revision: 1}, time.Now()); err != nil {
		t.Fatal("separately authorized fixture suspension", err)
	}
	if _, err := registry.FederatedAccount(t.Context(), identity, time.Now()); !errors.Is(err, operator.ErrInvalid) {
		t.Fatal("existing signed local suspension did not deny federated eligibility", err)
	}
	r = runLDAPReviewTest(t, f, plan, ca, secret, true, errDirectoryUnknown)
	if r.LocalGrantStatus != "suspended" || r.LocalBindingMatched || r.TLSVerified || r.ServiceAuthenticated || r.Reason != "local_authority_changed" {
		t.Fatal("locally suspended mapping still contacted directory", r)
	}
	t.Log("real directory unknown/mismatch cases and TLS/bind rejection verified; local eligibility changed only after a separate signed suspension")
}
