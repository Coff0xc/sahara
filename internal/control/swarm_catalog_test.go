package control

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/swarm"
)

func TestSwarmCatalogSearchAndPagination(t *testing.T) {
	const origin = "https://localhost:9443"
	f, issuer, _ := organizationFixture(t, origin)
	const endpoint = origin + "/api/v1/swarm?view=catalog"
	read := func(suffix, token string, expected int) catalogResponse {
		t.Helper()
		w := f.request(t, http.MethodGet, endpoint+suffix, token, nil)
		if w.Code != expected {
			t.Fatalf("%s: got %d, want %d", suffix, w.Code, expected)
		}
		var p catalogResponse
		if expected == 200 && (json.Unmarshal(w.Body.Bytes(), &p) != nil || p.Snapshot == "" || p.Items == nil ||
			len(p.Items) != p.Count || strings.Contains(w.Body.String(), "PO-0412") || w.Header().Get("Cache-Control") != "no-store") {
			t.Fatal("incomplete catalog or leaked sample")
		}
		return p
	}
	first := read("&limit=100", f.admin, 200)
	if first.Total != len(swarm.Catalog) || first.Matched != first.Total || first.Count != 100 || first.Next == "" {
		t.Fatal("incomplete first page")
	}
	seen := 0
	last := ""
	for page := first; ; page = read("&limit=100&cursor="+page.Next, f.admin, 200) {
		if page.Snapshot != first.Snapshot || page.Total != first.Total || page.Matched != first.Matched || page.Count == 0 {
			t.Fatal("snapshot or counts changed")
		}
		for _, item := range page.Items {
			if item.ID <= last {
				t.Fatal("duplicate or out of order ID")
			}
			seen++
			last = item.ID
		}
		if page.Next == "" {
			break
		}
	}
	if seen != first.Total {
		t.Fatal("missed records", seen, first.Total)
	}
	one := read("&q=ERP%20purchasing&group=business", f.admin, 200)
	if one.Matched != 1 || one.Count != 1 || one.Items[0].ID != "erp" || one.Items[0].Template != "purchase-review" {
		t.Fatal("ERP search", one)
	}
	w := f.request(t, "GET", endpoint+"&snapshot="+one.Snapshot+"&id=erp", f.admin, nil)
	var detail struct {
		Item     swarm.Capability `json:"item"`
		Snapshot string           `json:"snapshot"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &detail) != nil || detail.Item != one.Items[0] || detail.Snapshot != one.Snapshot {
		t.Fatal("detail does not match search")
	}
	if p := read("&q=absent-subject-98765", f.admin, 200); p.Matched != 0 || p.Count != 0 || p.Next != "" {
		t.Fatal("empty result substituted with sample")
	}
	for _, q := range []string{"&limit=101", "&q=a&q=b", "&id=erp", "&offset=5", "&view=history"} {
		read(q, f.admin, 422)
	}
	for _, q := range []string{"&limit=50", "&limit=100&q=ci", "&limit=100&group=business"} {
		read(q+"&cursor="+first.Next, f.admin, 409)
	}
	read("&snapshot="+first.Snapshot+"&id=missing", f.admin, 404)
	read("&snapshot=outdated&id=erp", f.admin, 409)
	read("", f.node, 401)
	if other := newControlFixture(t); other.request(t, "GET", endpoint+"&limit=100&cursor="+first.Next, other.admin, nil).Code != 409 {
		t.Fatal("cross-site cursor was accepted")
	}
	named := organizationLogin(t, f, issuer)
	read("&limit=100&cursor="+first.Next, named, 409)
	read("&snapshot="+first.Snapshot+"&id=erp", named, 409)
	p := read("&limit=100", named, 200)
	read("&limit=100&cursor="+p.Next, named, 200)
	edit := operator.Mutation{ID: "staff-auditor", Action: "role", Revision: 2, Role: operator.Analyst}
	if _, err := f.server.operatorRegistry().Apply(t.Context(), edit, time.Now()); err != nil {
		t.Fatal(err)
	}
	read("&limit=100&cursor="+p.Next, named, 401)
	read("&limit=100&cursor="+p.Next, organizationLoginAs(t, f, issuer, operator.Analyst), 403)
}
