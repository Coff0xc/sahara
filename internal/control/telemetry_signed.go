package control

import (
	"net/http"
	"os"
	"time"

	"github.com/Coff0xc/sahara/internal/analytics"
	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/serviceaccount"
)

func (s *Server) writeSignedSummary(w http.ResponseWriter, r *http.Request, report analytics.TelemetryReport) {
	if len(s.caseSigningKey) == 0 {
		api.Error(w, 503, "site_signing_unavailable")
		return
	}
	if report.Node != "" {
		api.Error(w, 422, "signed_summary_must_omit_node")
		return
	}
	now := time.Now().UTC()
	nodes, states, err := s.topologyNodes(r.Context(), now)
	if err != nil {
		s.storageError(w, err)
		return
	}
	registry := serviceaccount.Registry{StateDir: s.Config.StateDir, AuditKey: s.Config.AuditKey}
	accounts, err := registry.List(now)
	if err != nil {
		api.Error(w, 503, "service_account_registry_unavailable")
		return
	}
	op := analytics.Operations{Generated: now, Nodes: states, Policies: map[string]int{}, Services: map[string]map[string]int{}, Scenarios: map[string]int{}, Accounts: map[string]int{}, RequiresSSO: s.Config.RequireOperatorOIDC}
	for _, a := range accounts {
		op.Accounts[a.Status]++
	}
	for _, n := range nodes {
		if n.Registration != "revoked" {
			op.Policies[n.PolicyReport]++
		}
		for _, svc := range n.Services {
			if op.Services[svc.Name] == nil {
				op.Services[svc.Name] = map[string]int{}
			}
			op.Services[svc.Name][svc.State]++
		}
		for _, a := range n.Scenarios {
			op.Scenarios[a.State]++
		}
	}
	signed, err := (analytics.SiteSnapshot{Summary: report.SiteSummary, Tasks: report.Tasks, Operations: op}).Sign(s.caseSigningKey)
	if err != nil {
		api.Error(w, 422, "invalid_site_summary")
		return
	}
	api.JSON(w, 200, signed)
}

func (s *Server) verifiedRollup(w http.ResponseWriter, sites []analytics.SignedSite) {
	trust, err := analytics.ReadTrust(os.Getenv("TRAP_TELEMETRY_TRUST_FILE"))
	if err != nil {
		api.Error(w, 503, "site_trust_unavailable")
		return
	}
	rollup, diagnosis, err := analytics.ReviewSites(sites, trust, time.Now())
	if err != nil {
		api.JSON(w, 422, map[string]any{"detail": map[string]any{"code": "untrusted_or_overlapping_site_summaries", "diagnosis": diagnosis}})
		return
	}
	api.JSON(w, 200, rollup)
}
