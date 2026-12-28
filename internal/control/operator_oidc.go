package control

import (
	"net/http"
	"net/url"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/staffsso"
)

const (
	oidcRoot      = "/api/v1/operator/oidc"
	oidcChallenge = "__Host-sahara-login"
	oidcTicket    = "__Host-sahara-ticket"
)

func (s *Server) oidcRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET "+oidcRoot, func(w http.ResponseWriter, r *http.Request) {
		status := map[string]bool{"enabled": s.oidcOrigin(r)}
		if s.Config.RequireOperatorOIDC {
			status["required"] = true
		}
		api.JSON(w, 200, status)
	})
	mux.HandleFunc("POST "+oidcRoot+"/start", s.oidcPost(s.oidcStart))
	mux.HandleFunc("GET "+staffsso.CallbackPath, s.oidcCallback)
	mux.HandleFunc("POST "+oidcRoot+"/complete", s.oidcPost(s.oidcComplete))
}

func (s *Server) oidcOrigin(r *http.Request) bool {
	return s.sso != nil && r.TLS != nil && "https://"+r.Host == s.sso.Origin()
}

func (s *Server) oidcPost(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.oidcOrigin(r) || len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != s.sso.Origin() ||
			len(r.Header.Values("X-Sahara-Login")) != 1 || r.Header.Get("X-Sahara-Login") != "oidc" ||
			r.URL.RawQuery != "" || r.URL.ForceQuery || r.ContentLength != 0 || len(r.TransferEncoding) != 0 {
			api.Error(w, 403, "sso_unavailable")
			return
		}
		next(w, r)
	}
}

func setLoginCookie(w http.ResponseWriter, name, value string, lifetime time.Duration) {
	seconds := int(lifetime / time.Second)
	if value == "" {
		seconds = -1
	}
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, Path: "/", MaxAge: seconds})
}

func loginCookie(r *http.Request, name string) string {
	cookies := r.CookiesNamed(name)
	if len(cookies) != 1 || len(cookies[0].Value) > 128 {
		return ""
	}
	return cookies[0].Value
}

func (s *Server) oidcStart(w http.ResponseWriter, r *http.Request) {
	if !s.operatorLogins.Allow(api.Peer(r)) || !s.operatorGlobal.Allow("all") {
		s.throttled.Add(1)
		w.Header().Set("Retry-After", "60")
		api.Error(w, 429, "rate_limited")
		return
	}
	destination, cookie, err := s.sso.Begin(time.Now())
	if err != nil {
		w.Header().Set("Retry-After", "60")
		api.Error(w, 503, "operator_capacity")
		return
	}
	setLoginCookie(w, oidcTicket, "", 0)
	setLoginCookie(w, oidcChallenge, cookie, staffsso.LoginWindow)
	api.JSON(w, 200, map[string]string{"url": destination})
}

func (s *Server) oidcCallback(w http.ResponseWriter, r *http.Request) {
	if !s.oidcOrigin(r) || r.Method != http.MethodGet {
		api.Error(w, 403, "sso_unavailable")
		return
	}
	// Never echo the code, provider errors, cookies, identity or tokens.
	// The browser follows only a fixed same-origin redirect.
	fail := func() {
		s.authFailed.Add(1)
		http.Redirect(w, r, "/#sso-failed", http.StatusSeeOther)
	}
	if len(r.URL.RawQuery) > 8192 {
		fail()
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q["state"]) != 1 || len(q["code"]) != 1 || q.Has("error") ||
		q.Has("iss") && (len(q["iss"]) != 1 || q.Get("iss") != s.sso.Issuer()) {
		fail()
		return
	}
	for key, values := range q {
		if len(values) != 1 || (key != "state" && key != "code" && key != "iss" && key != "session_state") {
			fail()
			return
		}
	}
	identity, until, err := s.sso.Verify(r.Context(), loginCookie(r, oidcChallenge), q.Get("state"), q.Get("code"))
	if err != nil {
		fail()
		return
	}
	setLoginCookie(w, oidcChallenge, "", 0)
	account, err := s.operatorRegistry().FederatedAccount(r.Context(), identity, time.Now())
	if err != nil {
		fail()
		return
	}
	ticket, err := s.sso.Ticket(account, until, time.Now())
	if err != nil {
		fail()
		return
	}
	setLoginCookie(w, oidcTicket, ticket, staffsso.ExchangeWindow)
	http.Redirect(w, r, "/#sso-complete", http.StatusSeeOther)
}

func (s *Server) oidcComplete(w http.ResponseWriter, r *http.Request) {
	account, until, err := s.sso.Redeem(loginCookie(r, oidcTicket), time.Now())
	setLoginCookie(w, oidcTicket, "", 0)
	if err != nil {
		s.authFailed.Add(1)
		api.Error(w, 401, "sso_expired")
		return
	}
	if err = s.operatorRegistry().Current(r.Context(), account, time.Now()); err != nil {
		s.operatorFailure(w, err)
		return
	}
	session, key, err := s.operatorSessions.StartOIDC(account, time.Now().UTC(), until)
	if err != nil {
		s.operatorFailure(w, err)
		return
	}
	s.sendOperatorSession(w, r, session, key, "operator_sso_login")
}
