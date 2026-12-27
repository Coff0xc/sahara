package control

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/serviceaccount"
	"github.com/Coff0xc/sahara/internal/store"
)

type integrationAccountKey struct{}

// Only routes explicitly registered with an integration role accept service
// credentials. The administrator, approver and node checks remain independent.
func (value *Server) integration(role string, next http.HandlerFunc) http.Handler {
	admin := value.admin(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A client can require an explicit, single integration role. Never
		// satisfy that request through the administrator/operator fallback.
		const roleHeader = "X-Sahara-Service-Role"
		requested := r.Header.Values(roleHeader)
		deny := func() {
			value.authFailed.Add(1)
			w.Header().Set("WWW-Authenticate", "Bearer")
			api.Error(w, http.StatusUnauthorized, "unauthorized")
		}
		if len(requested) > 1 || (len(requested) == 1 && requested[0] != role) {
			deny()
			return
		}
		registry := serviceaccount.Registry{StateDir: value.Config.StateDir, AuditKey: value.Config.AuditKey}
		if token, ok := api.BearerToken(r); ok && r.Method == http.MethodGet && len(r.Header.Values("Authorization")) == 1 {
			if account, valid := registry.Authenticate(token, role, time.Now()); valid {
				if len(requested) == 1 {
					w.Header().Set(roleHeader, role)
					if role == serviceaccount.Monitor && r.Pattern == "GET /api/v1/health" {
						w.Header().Set("X-Sahara-Control-Version", Version)
						w.Header().Set("X-Sahara-Control-Schema", strconv.Itoa(store.SchemaVersion))
					}
				}
				slog.Info("integration_authorized", "account", account.ID, "role", role, "route", r.Pattern)
				w.Header().Set("Cache-Control", "no-store")
				ctx := store.WithActor(r.Context(), "service:"+account.ID, role, "")
				next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, integrationAccountKey{}, account.ID)))
				return
			}
		}
		if len(requested) > 0 {
			deny()
			return
		}
		admin.ServeHTTP(w, r)
	})
}
