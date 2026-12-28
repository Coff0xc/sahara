package control

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/serviceaccount"
	"github.com/Coff0xc/sahara/internal/staffsso"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

func organizationFixture(t *testing.T, origin string) (*controlFixture, *fixtureIDP, tls.Certificate) {
	t.Helper()
	f, issuer := fixtureSSO(t, origin, "success")
	dir := filepath.Dir(f.config.OperatorOIDCFile)
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal("cannot prepare synthetic TLS key")
	}
	leaf := x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"localhost"},
		NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, KeyUsage: x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, &leaf, &leaf, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal("cannot prepare fixture certificate")
	}
	key, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal("cannot prepare fixture key")
	}
	f.config.ControlTLSCert, f.config.ControlTLSKey = filepath.Join(dir, "control.pem"), filepath.Join(dir, "control.key")
	if privatefile.WriteExclusive(f.config.ControlTLSCert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})) != nil ||
		privatefile.WriteExclusive(f.config.ControlTLSKey, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key})) != nil {
		t.Fatal("cannot write ephemeral control certificate")
	}
	f.config.ApproverToken = strings.Repeat("q", 40)
	if _, err := f.server.operatorRegistry().Apply(t.Context(), operator.Mutation{
		Action: "role", ID: "staff-auditor", Role: operator.Administrator, Revision: 1,
	}, time.Now()); err != nil {
		t.Fatal("cannot give enrolled OIDC subject a management grant")
	}
	return f, issuer, tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}
}

func organizationLogin(t *testing.T, f *controlFixture, p *fixtureIDP) string {
	t.Helper()
	return organizationLoginAs(t, f, p, operator.Administrator)
}

func organizationLoginAs(t *testing.T, f *controlFixture, p *fixtureIDP, expected string) string {
	t.Helper()
	first := p.request(f, "POST", oidcRoot+"/start", nil)
	var auth struct{ URL string }
	if first.Code != 200 || json.Unmarshal(first.Body.Bytes(), &auth) != nil {
		t.Fatal("cannot start login")
	}
	u, err := url.Parse(auth.URL)
	if err != nil || !strings.HasPrefix(auth.URL, p.URL+"/authorize?") {
		t.Fatal("unexpected login destination")
	}
	q := u.Query()
	callback := staffsso.CallbackPath + "?code=" + p.register(q) + "&state=" + q.Get("state")
	cb := p.request(f, "GET", callback, oidcCookie(t, first, oidcChallenge))
	if cb.Code != 303 || cb.Header().Get("Location") != "/#sso-complete" {
		t.Fatal("organization login did not complete")
	}
	done := p.request(f, "POST", oidcRoot+"/complete", oidcCookie(t, cb, oidcTicket))
	var user struct {
		Session operator.Session
		Token   string
	}
	if done.Code != 201 || json.Unmarshal(done.Body.Bytes(), &user) != nil || user.Session.Account.Login != operator.OIDC ||
		user.Session.Account.Role != expected || !operator.IsSession(user.Token) {
		t.Fatalf("unexpected organization session status %d", done.Code)
	}
	return user.Token
}

func organizationRestart(t *testing.T, f *controlFixture, cfg config.Config) {
	t.Helper()
	if err := f.server.Close(); err != nil {
		t.Fatal("stop synthetic center")
	}
	server, err := New(t.Context(), cfg)
	if err != nil {
		t.Fatal("restart synthetic center", err)
	}
	f.server = server
	t.Cleanup(func() { _ = server.Close() })
}

func TestOrganizationLoginPolicy(t *testing.T) {
	const origin = "https://localhost:9650"
	f, p, _ := organizationFixture(t, origin)
	ctx := t.Context()
	company, local := f.config, f.config
	company.RequireOperatorOIDC, company.RequireOperatorOIDCSet = true, true
	r := f.server.operatorRegistry()
	caseID := queueCase(t, f).ID
	k := provisionTestOperator(t, f, operator.Analyst)
	localSession := loginTestOperator(t, f, k)
	if _, err := r.Apply(ctx, operator.Mutation{Action: "role", ID: "test-analyst", Role: operator.Administrator, Revision: 1}, time.Now()); !errors.Is(err, operator.ErrConflict) {
		t.Fatal("local administrator promotion was accepted")
	}
	check := func(cfg config.Config, want error) OperatorCheck {
		t.Helper()
		v, err := CheckOperatorLogin(ctx, cfg, f.server.Store.DB)
		if !errors.Is(err, want) || v.Ready != (want == nil) {
			t.Fatalf("wrong preflight result %+v, %v", v, err)
		}
		return v
	}
	if v := check(company, errLoginUnverified); v.Administrators != 1 || v.Verified != 0 {
		t.Fatal("enrollment alone counted as sign-in")
	}
	first := organizationLogin(t, f, p)
	if v := check(company, nil); v.Verified != 1 || v.Expiring != 1 || v.PreviouslyRequired {
		t.Fatal("incorrect readiness counts")
	}
	organizationRestart(t, f, company)
	if v := check(company, nil); !v.PreviouslyRequired || v.Approvers != 0 {
		t.Fatal("activation record missing")
	}
	do := func(method, path, token string, input any, status int) []byte {
		t.Helper()
		body, _ := json.Marshal(input)
		req := httptest.NewRequest(method, origin+path, bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp := httptest.NewRecorder()
		f.server.Handler.ServeHTTP(resp, req)
		if resp.Code != status {
			t.Fatalf("unexpected %s status %d, expected %d", method, resp.Code, status)
		}
		return resp.Body.Bytes()
	}
	for _, token := range []string{f.admin, f.node, k, first, localSession, company.ApproverToken} {
		do("GET", "/api/v1/overview", token, nil, 401)
		do("GET", "/api/v1/approvals", token, nil, 401)
		do("GET", "/api/v1/health", token, nil, 401)
	}
	do("POST", operatorSessionURL, k, map[string]string{"password": testOperatorPass}, 403)
	// Simulate a stale local session still resident in memory.
	account, err := r.Active(ctx, "test-analyst", time.Now())
	if err != nil {
		t.Fatal("local account not found")
	}
	_, resident, err := f.server.operatorSessions.Start(account, time.Now())
	if err != nil {
		t.Fatal("cannot seed local session")
	}
	do("GET", "/api/v1/alerts", resident, nil, 401)
	token := organizationLogin(t, f, p)
	for _, path := range []string{"/api/v1/overview", "/api/v1/health", "/api/v1/operators", "/api/v1/deliveries", "/api/v1/case-queue", "/api/v1/nodes", "/api/v1/policy"} {
		do("GET", path, token, nil, 200)
	}
	do("GET", "/api/v1/approvals", token, nil, 403)
	do("GET", "/api/v1/approvals/evidence", token, nil, 403)
	for _, suffix := range []string{"evidence", "report", "source-identity"} {
		do("POST", "/api/v1/sessions/"+uuid.NewString()+"/"+suffix, token, nil, 403)
	}
	input := store.AssignmentInput{Action: "claim", Expected: new(0), Operation: uuid.NewString()}
	var change store.AssignmentChange
	if json.Unmarshal(do("POST", "/api/v1/cases/"+caseID+"/assignments", token, input, 200), &change) != nil ||
		change.Actor != "operator:staff-auditor" || change.Owner != "staff-auditor" {
		t.Fatal("case attribution missing")
	}
	monitor := filepath.Join(filepath.Dir(company.OperatorOIDCFile), "monitor.token")
	service := serviceaccount.Registry{StateDir: company.StateDir, AuditKey: company.AuditKey}
	if _, err := service.Issue("monitor", serviceaccount.Monitor, monitor, time.Hour, time.Now()); err != nil {
		t.Fatal("cannot provision synthetic monitoring identity")
	}
	raw, err := os.ReadFile(monitor)
	if err != nil {
		t.Fatal("missing synthetic monitor")
	}
	do("GET", "/api/v1/health", strings.TrimSpace(string(raw)), nil, 200)
	do("GET", "/api/v1/overview", strings.TrimSpace(string(raw)), nil, 401)
	do("GET", "/api/v1/events/siem", strings.TrimSpace(string(raw)), nil, 401)
	siem := filepath.Join(filepath.Dir(company.OperatorOIDCFile), "siem.token")
	if _, err := service.Issue("siem", serviceaccount.SIEM, siem, time.Hour, time.Now()); err != nil {
		t.Fatal("cannot provision SIEM identity")
	}
	export, err := os.ReadFile(siem)
	if err != nil {
		t.Fatal("missing SIEM fixture")
	}
	do("GET", "/api/v1/events/siem", strings.TrimSpace(string(export)), nil, 200)
	do("GET", "/api/v1/health", strings.TrimSpace(string(export)), nil, 401)
	do("GET", "/internal/v1/policy", f.node, nil, 200)
	audit := string(do("GET", "/api/v1/audit", token, nil, 200))
	if !strings.Contains(audit, "operator:staff-auditor") || !strings.Contains(audit, operatorLoginPolicy) ||
		strings.Contains(audit, fixtureSubject) || strings.Contains(audit, fixtureSecret) || strings.Contains(audit, token) {
		t.Fatal("bad policy audit scope")
	}
	if _, err := r.Apply(ctx, operator.Mutation{Action: "suspend", ID: "staff-auditor", Revision: 2}, time.Now()); err != nil {
		t.Fatal("cannot suspend synthetic administrator")
	}
	do("GET", "/api/v1/overview", token, nil, 401)
	do("GET", "/api/v1/overview", f.admin, nil, 401)
	check(company, errLoginUnverified)
	if _, err := r.Apply(ctx, operator.Mutation{Action: "resume", ID: "staff-auditor", Revision: 3}, time.Now()); err != nil {
		t.Fatal("cannot resume synthetic administrator")
	}
	check(company, errLoginUnverified)
	if f.server.Close() != nil {
		t.Fatal("stop synthetic control")
	}
	for _, attempt := range []struct {
		cfg  config.Config
		want error
	}{{company, errLoginUnverified}, {local, errLoginOmitted}} {
		if s, err := New(ctx, attempt.cfg); s != nil || !errors.Is(err, attempt.want) {
			t.Fatal("unexpected automatic fallback")
		}
	}
	local.OperatorOIDCFile = ""
	if s, err := New(ctx, local); s != nil || !errors.Is(err, errLoginOmitted) {
		t.Fatal("missing profile unlocked the center")
	}
	local.RequireOperatorOIDCSet = true
	s, err := New(ctx, local)
	if err != nil {
		t.Fatal("explicit offline recovery", err)
	}
	defer s.Close()
	f.server = s
	do("GET", "/api/v1/overview", f.admin, nil, 200)
	if ok, err := s.Store.VerifyAudit(ctx); !ok || err != nil {
		t.Fatal("control audit invalid after recovery")
	}
}

func TestOrganizationLoginDutySeparation(t *testing.T) {
	f, p, _ := organizationFixture(t, "https://localhost:9650")
	organizationLogin(t, f, p)
	f.config.RequireOperatorOIDC = true
	organizationRestart(t, f, f.config)
	token := organizationLogin(t, f, p)
	status := func(path, credential string) int {
		req := httptest.NewRequest("GET", p.origin+path, nil)
		req.Header.Set("Authorization", "Bearer "+credential)
		resp := httptest.NewRecorder()
		f.server.Handler.ServeHTTP(resp, req)
		return resp.Code
	}
	for i, role := range []string{operator.Approver, operator.Evidence} {
		if _, err := f.server.operatorRegistry().Apply(t.Context(), operator.Mutation{
			Action: "role", Role: role, ID: "staff-auditor", Revision: 2 + i,
		}, time.Now()); err != nil {
			t.Fatal("change simulated shift assignment")
		}
		if status(operatorSessionURL, token) != 401 || status("/api/v1/overview", f.admin) != 401 {
			t.Fatal("prior grant survived shift change or fell back to shared login")
		}
		token = organizationLoginAs(t, f, p, role)
		approval, evidence := 403, 200
		if role == operator.Approver {
			approval, evidence = 200, 403
		}
		if status("/api/v1/approvals", token) != approval || status("/api/v1/approvals/evidence", token) != approval ||
			status("/api/v1/evidence-requests", token) != evidence || status("/api/v1/overview", token) != 403 {
			t.Fatal("inconsistent organization role boundary", role)
		}
		check, err := CheckOperatorLogin(t.Context(), f.config, f.server.Store.DB)
		if !errors.Is(err, errLoginUnverified) || check.Ready || check.Verified != 0 ||
			check.Approvers != 1-i || check.Evidence != i {
			t.Fatal("old role contributed to login readiness")
		}
	}
}

func TestOrganizationLoginProviderBoundary(t *testing.T) {
	f, p, _ := organizationFixture(t, "https://localhost:9650")
	organizationLogin(t, f, p)
	cfg := f.config
	cfg.RequireOperatorOIDC = true
	dir := filepath.Dir(cfg.OperatorOIDCFile)
	profile, err := os.ReadFile(cfg.OperatorOIDCFile)
	var settings map[string]any
	if err != nil || json.Unmarshal(profile, &settings) != nil {
		t.Fatal("missing issuer fixture")
	}
	ca := filepath.Join(dir, "candidate.pem")
	pemBytes, err := os.ReadFile(filepath.Join(dir, "ca.pem"))
	if err != nil || privatefile.WriteExclusive(ca, append(pemBytes, '\n')) != nil {
		t.Fatal("temporary CA")
	}
	settings["issuer_ca_file"] = ca
	candidate, _ := json.Marshal(settings)
	cfg.OperatorOIDCFile = filepath.Join(dir, "candidate.oidc.json")
	if privatefile.WriteExclusive(cfg.OperatorOIDCFile, candidate) != nil {
		t.Fatal("candidate issuer profile")
	}
	if report, err := CheckOperatorLogin(t.Context(), cfg, f.server.Store.DB); !errors.Is(err, errLoginUnverified) || !report.ProfileChecked || report.Ready {
		t.Fatal("CA changed without proving another login")
	}
	rotation := cfg
	rotation.RequireOperatorOIDC, rotation.RequireOperatorOIDCSet = false, true
	organizationRestart(t, f, rotation)
	organizationLogin(t, f, p)
	if report, err := CheckOperatorLogin(t.Context(), cfg, f.server.Store.DB); err != nil || !report.Ready {
		t.Fatal("CA rotation after fresh sign-in", err)
	}
	organizationRestart(t, f, cfg)
	other, _, _ := organizationFixture(t, p.origin)
	cfg.OperatorOIDCFile = other.config.OperatorOIDCFile
	if report, err := CheckOperatorLogin(t.Context(), cfg, f.server.Store.DB); !errors.Is(err, errLoginUnverified) || report.Ready {
		t.Fatal("login proof transferred between providers")
	}
	if err := f.server.Close(); err != nil {
		t.Fatal("close")
	}
	if s, err := New(t.Context(), cfg); s != nil || !errors.Is(err, errLoginUnverified) {
		t.Fatal("changed provider allowed without matching login")
	}
	cfg.OperatorOIDCFile = ""
	if s, err := New(t.Context(), cfg); s != nil || !errors.Is(err, staffsso.ErrSettings) {
		t.Fatal("enforced mode started without provider")
	}
	if permits(operator.Administrator, "GET", "GET /api/v1/unclassified") || permits(operator.Administrator, "HEAD", "GET /api/v1/overview") {
		t.Fatal("administrator received unclassified route")
	}
}

func TestOrganizationLoginBrowser(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON for synthetic organization login")
	}
	hub := httptest.NewUnstartedServer(nil)
	origin := "https://" + strings.Replace(hub.Listener.Addr().String(), "127.0.0.1", "localhost", 1)
	f, provider, pair := organizationFixture(t, origin)
	provisionTestOperator(t, f, operator.Analyst)
	organizationLogin(t, f, provider)
	f.config.RequireOperatorOIDC = true
	organizationRestart(t, f, f.config)
	hub.Config.Handler = f.server.Handler
	hub.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
	hub.StartTLS()
	defer hub.Close()
	cmd := exec.CommandContext(t.Context(), python, "-B", "testdata/organization_login.py")
	cmd.Stdin = strings.NewReader(origin + "\n" + provider.URL + "\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		stage := strings.TrimSpace(string(out))
		if len(stage) > 40 || strings.Trim(stage, "abcdefghijklmnopqrstuvwxyz0123456789_ ") != "" {
			stage = "browser"
		}
		t.Fatalf("organization sign-in failed at %s", stage)
	}
}
