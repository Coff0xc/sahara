package control

import (
	"net/http"
	"path/filepath"
	"time"

	"github.com/Coff0xc/sahara/internal/analytics"
	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/federation"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
)

const overviewRoute = "GET /api/v1/enterprise/overview"

// No caller-controlled filenames, remote addresses, roster, or keys. All
// three files must pass local file checks and the complete window must verify.
func verifiedWindow(dir, tenant string) (federation.SummaryReview, error) {
	if !filepath.IsAbs(dir) || privatefile.CheckDirectory(dir) != nil {
		return federation.SummaryReview{}, federation.ErrSummary
	}
	trust, err := analytics.ReadTrust(filepath.Join(dir, "trust.json"))
	if err != nil {
		return federation.SummaryReview{}, federation.ErrSummary
	}
	window, err := federation.ReadSummaryWindow(filepath.Join(dir, "window.json"))
	if err != nil || window.Tenant != tenant {
		return federation.SummaryReview{}, federation.ErrSummary
	}
	f, err := storage.OpenPrivate(filepath.Join(dir, "summaries.json"))
	if err != nil {
		return federation.SummaryReview{}, federation.ErrSummary
	}
	defer f.Close()
	signed, err := federation.ReadSignedSummaries(f)
	if err != nil {
		return federation.SummaryReview{}, federation.ErrSummary
	}
	return federation.ReviewSummaries(window, signed, trust, time.Now().UTC())
}

func (s *Server) enterpriseOverview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		api.Error(w, 400, "invalid_overview_query")
		return
	}
	if s.Config.EnterpriseOverviewDir == "" {
		api.Error(w, 404, "overview_disabled")
		return
	}
	ctx := r.Context()
	g, ok := ctx.Value(policyContextKey{}).(policyContext)
	session, authenticated := ctx.Value(operatorSessionKey{}).(operator.Session)
	if !ok || !authenticated || g.permission != scopedPermission(overviewRoute) {
		s.rejectSiteGrant(w, r)
		return
	}
	review, err := verifiedWindow(s.Config.EnterpriseOverviewDir, g.home.Tenant)
	if err != nil {
		api.Error(w, 503, "summary_window_unavailable")
		return
	}
	// Re-read before disclosure. A policy change during verification revokes
	// this request, even if the replacement uses the same revision.
	policy, err := enterprise.LoadSitePolicy(s.Config.EnterprisePolicyFile)
	if err != nil {
		s.rejectSiteGrant(w, r)
		return
	}
	now := time.Now()
	digest, err := policy.Authorize(g.home, session.Account, g.permission, now)
	if err != nil || digest != g.digest || s.operatorRegistry().Current(ctx, session.Account, now) != nil {
		s.rejectSiteGrant(w, r)
		return
	}
	level := ""
	for _, grant := range policy.Grants {
		if grant.Operator == session.Account.ID {
			level = grant.Level
			break
		}
	}
	view, err := federation.OverviewFor(review, g.home, level)
	if err != nil {
		s.rejectSiteGrant(w, r)
		return
	}
	api.JSON(w, 200, view)
}
