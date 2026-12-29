package control

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/analytics"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/federation"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/google/uuid"
)

func TestEnterpriseOverview(t *testing.T) {
	f, p := policyFixture(t)
	user := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Auditor))
	dir := filepath.Join(f.config.StateDir, "regional")
	if err := privatefile.Mkdir(dir); err != nil {
		t.Fatal(err)
	}
	f.server.Config.EnterpriseOverviewDir = dir
	const url = "/api/v1/enterprise/overview"
	if got := f.request(t, "GET", url, user, nil); got.Code != 403 {
		t.Fatal("summary without explicit overview permission", got.Code)
	}
	var idx int
	for i, g := range p.Grants {
		if g.Role == operator.Auditor {
			idx = i
		}
	}
	p.Grants[idx].Permissions = append(p.Grants[idx].Permissions, scopedPermission(overviewRoute))
	installSitePolicy(t, f, p)
	if got := f.request(t, "GET", url, user, nil); got.Code != 503 || strings.Contains(got.Body.String(), dir) {
		t.Fatal(got.Code, got.Body)
	}
	now := time.Now().UTC().Truncate(time.Second)
	window := federation.SummaryWindow{Tenant: p.Binding.Tenant, From: now.Add(-time.Hour), Until: now.Add(-time.Minute)}
	trust := analytics.Trust{}
	var signed []federation.SignedSummary
	for i, home := range []enterprise.Binding{p.Binding, {Tenant: p.Binding.Tenant, Region: "america", Site: "site-b", Residency: "america"}, {Tenant: p.Binding.Tenant, Region: "europe", Site: "site-c", Residency: "europe"}} {
		pub, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		lineage := uuid.NewString()
		window.Sites = append(window.Sites, federation.SummarySite{Binding: home, Lineage: lineage, RetentionDays: 1, MaxAgeSeconds: 180})
		if i == 2 {
			continue
		}
		stream := uuid.NewString()
		trust[stream] = analytics.SitePin{PublicKey: hex.EncodeToString(pub), Lineage: lineage, Expires: now.Add(time.Hour)}
		data := federation.Summary{Binding: home, From: window.From, Until: window.Until, Generated: now, Heartbeat: now, Revision: 1, Stream: stream, ActualRevision: 2, TargetRevision: 3, Registered: 4, Healthy: 3, Requests: int64(100 - 90*i), Rejected: int64(1 + i)}
		item, err := data.Sign(key)
		if err != nil {
			t.Fatal(err)
		}
		signed = append(signed, item)
	}
	write := func(name string, content any) {
		t.Helper()
		raw, err := json.Marshal(content)
		if err != nil {
			t.Fatal(err)
		}
		if err = privatefile.WriteExclusive(filepath.Join(dir, name), raw); err != nil {
			t.Fatal(err)
		}
	}
	write("window.json", window)
	write("trust.json", trust)
	write("summaries.json", signed)
	res := f.request(t, "GET", url, user, nil)
	var view federation.Overview
	if res.Code != 200 || res.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(res.Body.Bytes(), &view) != nil || len(view.Regions) != 3 || view.Worst != "america" || view.Totals.Missing != 1 || *view.Totals.Requests != 110 || *view.Totals.Rejected != 3 || strings.Contains(res.Body.String(), "site-a") {
		t.Fatal(res.Code, res.Body)
	}
	if res = f.request(t, "GET", url+"?level=region", user, nil); res.Code != 400 {
		t.Fatal(res.Code)
	}
	for _, level := range []string{"region", "site"} {
		p.Grants[idx].Level = level
		installSitePolicy(t, f, p)
		res = f.request(t, "GET", url, user, nil)
		if res.Code != 200 || !strings.Contains(res.Body.String(), "site-a") || strings.Contains(res.Body.String(), "site-b") || strings.Contains(res.Body.String(), "america") || strings.Contains(res.Body.String(), signed[0].Summary.Stream) {
			t.Fatal(res.Code, res.Body)
		}
	}
	signed[0].Summary.Requests++
	raw, _ := json.Marshal(signed)
	if err := os.WriteFile(filepath.Join(dir, "summaries.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if res = f.request(t, "GET", url, user, nil); res.Code != 503 || strings.Contains(res.Body.String(), "site-a") {
		t.Fatal("invalid snapshot reused", res.Code, res.Body)
	}
}
