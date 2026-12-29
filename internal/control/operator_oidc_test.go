package control

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/staffsso"
	jose "github.com/go-jose/go-jose/v4"
)

// Ephemeral local issuer. An authorization request creates a one-time code
// and the token handler checks PKCE, callback and client authentication.
type fixtureIDP struct {
	*httptest.Server
	origin    string
	mu        sync.Mutex
	codes     map[string]url.Values
	scenario  string
	exchanges int
}

const (
	fixtureClient  = "sahara-fixture"
	fixtureSubject = "oidc-subject-only-fixture"
	fixtureSecret  = "oidc-test-confidential-client-only"
)

func (p *fixtureIDP) register(q url.Values) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	code := rand.Text()
	p.codes[code] = q
	return code
}

func fixtureSSO(t *testing.T, origin string, scenario string) (*controlFixture, *fixtureIDP) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: key}, (&jose.SignerOptions{}).WithHeader("kid", "local"))
	if err != nil {
		t.Fatal(err)
	}
	p := &fixtureIDP{origin: origin, codes: map[string]url.Values{}, scenario: scenario}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("client_id") != fixtureClient || q.Get("redirect_uri") != origin+staffsso.CallbackPath ||
			q.Get("response_type") != "code" || q.Get("scope") != "openid" || q.Get("state") == "" || q.Get("nonce") == "" ||
			q.Get("code_challenge_method") != "S256" || q.Get("max_age") != "3600" || q.Get("acr_values") != "urn:fixture:staff" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected authorization request")
			w.WriteHeader(400)
			return
		}
		code := p.register(q)
		result := url.Values{"state": {q.Get("state")}, "code": {code}, "iss": {p.URL}}
		http.Redirect(w, r, origin+staffsso.CallbackPath+"?"+result.Encode(), http.StatusFound)
	})
	mux.HandleFunc("GET /keys", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected headers on key lookup")
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "local", Algorithm: "ES256", Use: "sig"}}})
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		p.mu.Lock()
		code := r.FormValue("code")
		q, exists := p.codes[code]
		delete(p.codes, code)
		p.exchanges++
		p.mu.Unlock()
		hash := sha256.Sum256([]byte(r.FormValue("code_verifier")))
		if !ok || user != fixtureClient || pass != fixtureSecret || !exists || r.FormValue("grant_type") != "authorization_code" ||
			r.FormValue("redirect_uri") != origin+staffsso.CallbackPath || q.Get("code_challenge") != base64.RawURLEncoding.EncodeToString(hash[:]) {
			t.Error("invalid client, code or proof key")
			w.WriteHeader(400)
			return
		}
		now := time.Now().Unix()
		claims := map[string]any{"iss": p.URL, "sub": fixtureSubject, "aud": fixtureClient, "azp": fixtureClient, "iat": now,
			"exp": now + 300, "nonce": q.Get("nonce"), "auth_time": now - 20, "amr": []string{"pwd", "mfa"}, "acr": "urn:fixture:staff"}
		switch p.scenario {
		case "no-mfa":
			claims["amr"] = []string{"pwd"}
		case "other-acr":
			claims["acr"] = "urn:fixture:other"
		case "bad-nonce":
			claims["nonce"] = "invalid"
		case "unknown":
			claims["sub"] = "other-subject"
		case "other-client":
			claims["azp"] = "second"
		case "old-login":
			claims["auth_time"] = now - 3700
		case "expired":
			claims["exp"] = now - 1
		case "unexpected-audience":
			claims["aud"] = []string{fixtureClient, "third-service"}
		case "redirect":
			http.Redirect(w, r, p.URL+"/unexpected", http.StatusTemporaryRedirect)
			return
		}
		body, _ := json.Marshal(claims)
		signed, err := signer.Sign(body)
		if err != nil {
			t.Error("signing local fixture")
			return
		}
		raw, err := signed.CompactSerialize()
		if err != nil {
			t.Error("serializing local fixture")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"id_token": raw, "access_token": "discard-test-access", "token_type": "Bearer", "expires_in": 300})
	})
	mux.HandleFunc("/unexpected", func(w http.ResponseWriter, r *http.Request) { t.Error("issuer redirect followed") })
	provider := httptest.NewUnstartedServer(mux)
	p.Server = provider
	provider.StartTLS()
	t.Cleanup(provider.Close)
	dir := filepath.Join(t.TempDir(), "组织 登录")
	if err := privatefile.Mkdir(dir); err != nil {
		t.Fatal(err)
	}
	ca := filepath.Join(dir, "ca.pem")
	if err := privatefile.WriteExclusive(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: provider.Certificate().Raw})); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "staff.oidc.json")
	body, _ := json.Marshal(map[string]any{"origin": origin, "issuer": p.URL, "authorization_endpoint": p.URL + "/authorize", "token_endpoint": p.URL + "/token",
		"client_id": fixtureClient, "client_secret": fixtureSecret, "issuer_ca_file": ca, "jwks_uri": p.URL + "/keys", "required_acr": "urn:fixture:staff"})
	if err := privatefile.WriteExclusive(path, body); err != nil {
		t.Fatal(err)
	}
	f := newControlFixtureWithConfig(t, func(cfg *config.Config) {
		cfg.OperatorOIDCFile = path
		cfg.ControlTLSCert, cfg.ControlTLSKey = "httptest.pem", "httptest.key"
		cfg.ControlURL = origin
	})
	_, err = f.server.operatorRegistry().Apply(t.Context(), operator.Mutation{
		ID: "staff-auditor", Action: "enroll", Role: operator.Auditor, Lifetime: time.Hour,
		Identity: operator.Identity{Issuer: p.URL, ClientID: fixtureClient, Subject: fixtureSubject},
	}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return f, p
}

func (p *fixtureIDP) request(f *controlFixture, method, path string, cookie *http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, p.origin+path, nil)
	if method == "POST" {
		req.Header.Set("Origin", p.origin)
		req.Header.Set("X-Sahara-Login", "oidc")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	f.server.Handler.ServeHTTP(rec, req)
	return rec
}

func oidcCookie(t *testing.T, r *httptest.ResponseRecorder, name string) *http.Cookie {
	t.Helper()
	for _, cookie := range r.Result().Cookies() {
		if cookie.Name == name && cookie.Value != "" && cookie.Secure && cookie.HttpOnly && cookie.Path == "/" && cookie.SameSite == http.SameSiteLaxMode && cookie.Domain == "" && cookie.MaxAge > 0 {
			return cookie
		}
	}
	t.Fatal("missing secure login cookie")
	return nil
}

func TestOIDCFederation(t *testing.T) {
	for _, s := range []string{"success", "no-mfa", "other-acr", "bad-nonce", "unknown", "other-client", "old-login", "expired", "unexpected-audience", "redirect", "suspend", "audit-unavailable"} {
		t.Run(s, func(t *testing.T) {
			f, p := fixtureSSO(t, "https://console.example.invalid", s)
			first := p.request(f, "POST", oidcRoot+"/start", nil)
			var auth struct{ URL string }
			if first.Code != 200 || json.Unmarshal(first.Body.Bytes(), &auth) != nil {
				t.Fatal("start", first.Code)
			}
			u, err := url.Parse(auth.URL)
			if err != nil || !strings.HasPrefix(auth.URL, p.URL+"/authorize?") || strings.Contains(auth.URL, fixtureSecret) {
				t.Fatal("authorization URL")
			}
			q := u.Query()
			code := p.register(q)
			callback := staffsso.CallbackPath + "?code=" + code + "&state=" + q.Get("state") + "&iss=" + url.QueryEscape(p.URL)
			cookie := oidcCookie(t, first, oidcChallenge)
			for _, attempt := range []struct {
				url    string
				cookie *http.Cookie
			}{
				{callback, nil}, {callback + "&state=duplicate", cookie}, {callback + "&code=duplicate", cookie}, {callback + "&error=aborted", cookie},
				{strings.Replace(callback, q.Get("state"), "mismatch", 1), cookie},
			} {
				if r := p.request(f, "GET", attempt.url, attempt.cookie); r.Code != 303 || r.Header().Get("Location") != "/#sso-failed" {
					t.Fatal("invalid login callback accepted")
				}
			}
			cb := p.request(f, "GET", callback, cookie)
			if cb.Code != 303 || cb.Header().Get("Cache-Control") != "no-store" || cb.Header().Get("Referrer-Policy") != "no-referrer" ||
				strings.Contains(cb.Body.String(), code) || strings.Contains(cb.Body.String(), fixtureSubject) {
				t.Fatal("callback disclosure")
			}
			if r := p.request(f, "GET", callback, cookie); r.Header().Get("Location") != "/#sso-failed" {
				t.Fatal("consumed callback")
			}
			p.mu.Lock()
			count := p.exchanges
			p.mu.Unlock()
			if count != 1 {
				t.Fatalf("issuer exchanges %d", count)
			}
			if s != "success" && s != "suspend" && s != "audit-unavailable" {
				if cb.Header().Get("Location") != "/#sso-failed" {
					t.Fatal("accepted unsupported assertion")
				}
				return
			}
			if cb.Header().Get("Location") != "/#sso-complete" {
				t.Fatal("no authorized return")
			}
			ticket := oidcCookie(t, cb, oidcTicket)
			if s == "suspend" {
				if _, err := f.server.operatorRegistry().Apply(t.Context(), operator.Mutation{Action: "suspend", ID: "staff-auditor", Revision: 1}, time.Now()); err != nil {
					t.Fatal(err)
				}
			}
			if s == "audit-unavailable" {
				_ = f.server.Store.Close()
			}
			done := p.request(f, "POST", oidcRoot+"/complete", ticket)
			if replay := p.request(f, "POST", oidcRoot+"/complete", ticket); replay.Code != 401 {
				t.Fatal("receipt accepted twice")
			}
			if s != "success" {
				if done.Code < 400 || strings.Contains(done.Body.String(), "os1.") {
					t.Fatal("expected failure", done.Code)
				}
				return
			}
			var got struct {
				Token   string
				Session operator.Session
			}
			if done.Code != 201 || json.Unmarshal(done.Body.Bytes(), &got) != nil || got.Session.Account.Role != operator.Auditor ||
				got.Session.End.Sub(got.Session.Started) > 5*time.Minute || got.Session.Account.Login != operator.OIDC || !operator.IsSession(got.Token) {
				t.Fatal("SSO session", done.Code)
			}
			if f.request(t, "GET", "/api/v1/alerts", got.Token, nil).Code != 403 {
				t.Fatal("unexpected role")
			}
			r := f.request(t, "GET", "/api/v1/audit", got.Token, nil)
			if r.Code != 200 || !strings.Contains(r.Body.String(), "operator_sso_login") || !strings.Contains(r.Body.String(), "operator:staff-auditor") {
				t.Fatal("missing attributed SSO audit")
			}
			for _, sensitive := range []string{fixtureSubject, fixtureSecret, code, ticket.Value, got.Token, cookie.Value, "discard-test-access"} {
				if strings.Contains(r.Body.String(), sensitive) {
					t.Fatal("sensitive field in audit")
				}
			}
		})
	}
}

func TestOIDCOriginAndOptIn(t *testing.T) {
	f := newControlFixture(t)
	if r := f.request(t, "GET", oidcRoot, "", nil); r.Code != 200 || !strings.Contains(r.Body.String(), `"enabled":false`) {
		t.Fatal("SSO default")
	}
	f, p := fixtureSSO(t, "https://console.example.invalid", "success")
	for _, test := range []struct{ target, origin, header string }{
		{"http://console.example.invalid", p.origin, "oidc"},
		{p.origin, "https://other.invalid", "oidc"}, {p.origin, p.origin, ""},
		{"https://alias.invalid", p.origin, "oidc"},
	} {
		req := httptest.NewRequest("POST", test.target+oidcRoot+"/start", nil)
		req.Header.Set("Origin", test.origin)
		req.Header.Set("X-Sahara-Login", test.header)
		rec := httptest.NewRecorder()
		f.server.Handler.ServeHTTP(rec, req)
		if rec.Code != 403 || rec.Header().Get("Set-Cookie") != "" {
			t.Fatal("unexpected origin", rec.Code)
		}
	}
}

func TestOIDCConsole(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON for isolated browser test")
	}
	hub := httptest.NewUnstartedServer(nil)
	origin := "https://" + strings.Replace(hub.Listener.Addr().String(), "127.0.0.1", "localhost", 1)
	f, _ := fixtureSSO(t, origin, "success")
	hub.Config.Handler = f.server.Handler
	hub.StartTLS()
	defer hub.Close()
	cmd := exec.CommandContext(t.Context(), python, "-B", "testdata/operator_sso.py")
	cmd.Stdin = strings.NewReader(origin + "\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("SSO console: %v\n%s", err, out)
	}
}
