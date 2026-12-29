package enterprise

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
)

func samplePolicy(now time.Time) (SitePolicy, operator.Account) {
	account := operator.Account{ID: "synthetic", Role: operator.Auditor, Revision: 2, Issued: now.Unix() - 10, Expires: now.Unix() + 120, Status: "active"}
	b, _ := ParseBinding("tenant/asia/one/resident")
	return SitePolicy{Format: PolicyFormat, Revision: 5, Binding: b, From: now, Until: now.Add(time.Minute), Grants: []SiteGrant{{Operator: account.ID, Role: account.Role, Level: "headquarters", Revision: account.Revision, Permissions: []Permission{{"read", "summary"}}}}}, account
}

func TestEnterprisePolicyMatrix(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	cases := map[Permission]string{
		{"read", "summary"}: "all", {"export", "summary"}: "all", {"overview", "summary"}: "all", {"handoff", "cases"}: "region/administrator",
		{"read", "inventory"}: "site/administrator", {"assign", "inventory"}: "site/administrator", {"plan", "inventory"}: "site/administrator",
		{"publish", "scenario"}: "site/publisher", {"review", "evidence"}: "region/approver", {"hold", "evidence"}: "region/approver",
		{"request", "evidence"}: "site/evidence", {"read", "original"}: "site/evidence", {"investigate", "observations"}: "site/analyst",
		{"export", "original"}: "never", {"read", "unknown"}: "never",
		{"review", "placement"}: "region/approver", {"publish", "placement"}: "site/publisher",
	}
	for _, role := range []string{"administrator", "publisher", "approver", "evidence", "analyst", "auditor"} {
		for _, level := range []string{"headquarters", "region", "site"} {
			for permission, matrix := range cases {
				p, a := samplePolicy(now)
				a.Role = role
				g := &p.Grants[0]
				g.Role, g.Level, g.Permissions[0] = role, level, permission
				hash, err := p.Authorize(p.Binding, a, permission, now)
				want := matrix == "all" || matrix == level+"/"+role
				if (err == nil) != want || (hash != "") != want {
					t.Fatalf("%s/%s %+v wanted %v: %v", level, role, permission, want, err)
				}
			}
		}
	}
}

func TestEnterprisePolicyAuthorityAndExpiry(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	for _, change := range []func(*SitePolicy, *operator.Account){
		func(p *SitePolicy, a *operator.Account) { p.Binding.Tenant = "other" },
		func(p *SitePolicy, a *operator.Account) { p.Binding.Region = "other" },
		func(p *SitePolicy, a *operator.Account) { p.Binding.Site = "other" },
		func(p *SitePolicy, a *operator.Account) { p.Binding.Residency = "other" },
		func(p *SitePolicy, a *operator.Account) { a.ID = "other" },
		func(p *SitePolicy, a *operator.Account) { a.Revision++ },
		func(p *SitePolicy, a *operator.Account) { a.Role = "analyst" },
		func(p *SitePolicy, a *operator.Account) { a.Status = "suspended" },
		func(p *SitePolicy, a *operator.Account) { p.Grants = append(p.Grants, p.Grants[0]) },
		func(p *SitePolicy, a *operator.Account) { p.Grants[0].Permissions[0].Action = "export" },
		func(p *SitePolicy, a *operator.Account) { p.From = now.Add(time.Second) },
		func(p *SitePolicy, a *operator.Account) { p.Until = now },
	} {
		p, a := samplePolicy(now)
		original := p.Binding
		change(&p, &a)
		if _, err := p.Authorize(original, a, Permission{"read", "summary"}, now); err == nil {
			t.Fatal("invalid permission accepted")
		}
	}
	dir := filepath.Join(t.TempDir(), "private")
	if err := privatefile.Mkdir(dir); err != nil {
		t.Fatal(err)
	}
	p, _ := samplePolicy(now)
	raw, _ := json.Marshal(p)
	for i, body := range []string{string(raw), strings.Replace(string(raw), "{", `{"Revision":4,`, 1), strings.Replace(string(raw), "{", `{"revision":4,`, 1), strings.Replace(string(raw), "{", `{"extra":4,`, 1), string(raw) + string(raw)} {
		path := filepath.Join(dir, string(rune('a'+i)))
		if err := privatefile.WriteExclusive(path, []byte(body)); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadSitePolicy(path); (err == nil) != (i == 0) {
			t.Fatalf("malformed policy case %d: %v", i, err)
		}
	}
}

func BenchmarkEnterprisePolicy(b *testing.B) {
	now := time.Unix(1_700_000_000, 0).UTC()
	p, a := samplePolicy(now)
	for b.Loop() {
		if _, err := p.Authorize(p.Binding, a, Permission{"read", "summary"}, now); err != nil {
			b.Fatal(err)
		}
	}
}
