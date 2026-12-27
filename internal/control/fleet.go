package control

import (
	"crypto/x509"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/fleet"
	"github.com/Coff0xc/sahara/internal/sourcecontext"
)

// The hub must demonstrate that its actual serving chain matches the pinned
// root and origin embedded in every device file. No DNS lookup or remote call
// occurs during preparation or activation. Recheck after certificate changes.
func (s *Server) fleetTLS(origin string, ca []byte, now time.Time) bool {
	if !fleet.ValidOrigin(origin) || fleet.CheckCA(ca, now) != nil {
		return false
	}
	s.lifecycleMu.Lock()
	srv := s.httpServer
	s.lifecycleMu.Unlock()
	if srv == nil || srv.TLSConfig == nil || len(srv.TLSConfig.Certificates) != 1 {
		return false
	}
	chain := srv.TLSConfig.Certificates[0].Certificate
	if len(chain) == 0 {
		return false
	}
	leaf, err := x509.ParseCertificate(chain[0])
	if err != nil {
		return false
	}
	roots, intermediates := x509.NewCertPool(), x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		return false
	}
	for _, der := range chain[1:] {
		crt, err := x509.ParseCertificate(der)
		if err != nil {
			return false
		}
		intermediates.AddCert(crt)
	}
	u, _ := url.Parse(origin)
	_, err = leaf.Verify(x509.VerifyOptions{DNSName: u.Hostname(), Roots: roots, Intermediates: intermediates, CurrentTime: now, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}})
	return err == nil
}

func (s *Server) fleetOperation(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.TLS == nil || s.Config.ControlTLSCert == "" || sourcecontext.Managed(s.Config.StateDir) {
		api.Error(w, 403, "standalone_control_tls_required")
		return
	}
	if r.URL.RawQuery != "" {
		api.Error(w, 400, "unexpected_query")
		return
	}
	if !s.fleetLimit.Allow("fleet") {
		s.throttled.Add(1)
		w.Header().Set("Retry-After", "60")
		api.Error(w, 429, "rate_limited")
		return
	}
	report := func(err error) {
		switch {
		case errors.Is(err, fleet.ErrPlan), errors.Is(err, fleet.ErrBundle):
			api.Error(w, 422, "invalid_fleet_plan")
		case errors.Is(err, fleet.ErrBatch):
			api.Error(w, 422, "invalid_fleet_batch")
		default:
			s.nodeError(w, err)
		}
	}
	origin := "https://" + r.Host
	if r.Pattern == "POST /api/v1/fleet/recover" {
		var input fleet.Recovery
		if !api.DecodeJSON(w, r, &input, fleet.MaxRecoveryBytes) {
			return
		}
		now := time.Now()
		if input.Batch.Origin != origin || !s.fleetTLS(origin, input.Batch.CA, now) ||
			len(r.Header.Values("X-Sahara-Fleet-Confirm")) != 1 || r.Header.Get("X-Sahara-Fleet-Confirm") != input.Archive ||
			len(r.Header.Values("X-Sahara-Fleet-Witness")) != 1 || r.Header.Get("X-Sahara-Fleet-Witness") != input.Witness.Digest() {
			api.Error(w, 409, "fleet_recovery_confirmation_required")
			return
		}
		state, err := s.Registry.RecoverFleet(r.Context(), input, now)
		if err != nil {
			report(err)
			return
		}
		api.JSON(w, 200, state)
		return
	}
	if r.Pattern == "POST /api/v1/fleet/prepare" {
		var plan fleet.Plan
		if !api.DecodeJSON(w, r, &plan, 96<<10) {
			return
		}
		now := time.Now()
		if err := plan.Validate(now); err != nil {
			report(err)
			return
		}
		if plan.Origin != origin || !s.fleetTLS(origin, plan.CA, now) {
			api.Error(w, 422, "fleet_origin_or_ca_mismatch")
			return
		}
		batch, err := s.Registry.PrepareFleet(r.Context(), plan, now)
		if err != nil {
			report(err)
			return
		}
		api.JSON(w, http.StatusCreated, batch)
		return
	}
	var b fleet.Batch
	if !api.DecodeJSON(w, r, &b, fleet.MaxBatchBytes) {
		return
	}
	activate := r.Pattern == "POST /api/v1/fleet/activate"
	now := time.Now()
	if r.Pattern == "POST /api/v1/fleet/witness" {
		if b.Origin != origin || !s.fleetTLS(origin, b.CA, now) {
			api.Error(w, 422, "fleet_origin_or_ca_mismatch")
			return
		}
		state, err := s.Registry.WitnessFleet(r.Context(), b, now)
		if err != nil {
			report(err)
			return
		}
		api.JSON(w, 200, state)
		return
	}
	if b.Origin != origin || !fleet.ValidOrigin(origin) || activate && !s.fleetTLS(origin, b.CA, now) {
		api.Error(w, 422, "fleet_origin_or_ca_mismatch")
		return
	}
	if activate && (len(r.Header.Values("X-Sahara-Fleet-Confirm")) != 1 || r.Header.Get("X-Sahara-Fleet-Confirm") != b.Digest()) {
		api.Error(w, 409, "fleet_digest_required")
		return
	}
	status, err := s.Registry.CheckFleet(r.Context(), b, now, activate)
	if err != nil {
		report(err)
		return
	}
	api.JSON(w, 200, status)
}
