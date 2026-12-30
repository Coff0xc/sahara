package control

import (
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/swarm"
)

func TestSwarmFulfillmentDeployment(t *testing.T) {
	f := newControlFixture(t)
	v := registeredRuntime(t, f, "http")
	const endpoint = "/api/v1/swarm"
	list := f.request(t, "GET", endpoint+"?view=catalog&group=fulfillment", f.admin, nil)
	var catalog catalogResponse
	if list.Code != 200 || json.Unmarshal(list.Body.Bytes(), &catalog) != nil || catalog.Count != 12 ||
		catalog.Matched != 12 || strings.Contains(list.Body.String(), "PO-0413") {
		t.Fatal("missing fulfillment catalog or exposed sample data", list.Code, catalog.Count)
	}
	card := swarmCard{Node: "edge-01", Generation: 1, Language: "auto", X: 25, Y: 160}
	for _, item := range catalog.Items {
		if item.Mode != "snapshot" || item.Template != "" || item.Path != "/fulfillment/v1/"+strings.TrimPrefix(item.ID, "fulfillment-") {
			t.Fatal("wrong fulfillment capability", item.ID)
		}
		card.Services = append(card.Services, item.ID)
	}
	publish := func(version int, cards []swarmCard, want int) {
		t.Helper()
		res := f.request(t, "PUT", endpoint, f.admin, map[string]any{"expected": version, "confirm": true, "cards": cards})
		if res.Code != want {
			t.Fatalf("publish %d: got %d want %d", version, res.Code, want)
		}
	}
	syncNode := func() {
		t.Helper()
		if err := v.Synchronize(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	visit := func(method, path string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Accept-Language", "ja-JP")
		v.Handler().ServeHTTP(w, req)
		return w
	}
	for _, ids := range [][]string{{"fulfillment-receipts", "fulfillment-receipts"}, {"fulfillment-unlisted"}, {"/fulfillment/v1/receipts"}} {
		bad := card
		bad.Services = ids
		publish(0, []swarmCard{bad}, 422)
	}
	publish(0, []swarmCard{card}, 200)
	syncNode()
	for _, item := range catalog.Items {
		w := visit("GET", item.Path)
		if w.Code != 200 || w.Header().Get("Content-Language") != "ja" || w.Body.String() != swarm.Render(item.Service, "ja") {
			t.Fatalf("unfiltered %s: %d", item.ID, w.Code)
		}
	}
	const path = "/fulfillment/v1/receipts"
	const filtered = path + "?order_id=PO-0413&status=dispatched&revision=2"
	get := visit("GET", filtered)
	head := visit("HEAD", filtered)
	if get.Code != 200 || !strings.Contains(get.Body.String(), `"received_units":4`) || strings.Contains(get.Body.String(), "PO-0412") ||
		head.Code != 200 || head.Body.Len() != 0 || head.Header().Get("Content-Length") != strconv.Itoa(get.Body.Len()) ||
		head.Header().Get("Content-Language") != "ja" {
		t.Fatal("GET/HEAD projection mismatch", get.Code, head.Code)
	}
	for _, tc := range []struct {
		method, query string
		code          int
	}{
		{"GET", "?order_id=private-marker", 422}, {"GET", "?revision=4", 409}, {"HEAD", "?status=private-marker", 422}, {"POST", "", 405},
	} {
		w := visit(tc.method, path+tc.query)
		if w.Code != tc.code || strings.Contains(w.Body.String(), "private-marker") || tc.method == "HEAD" && w.Body.Len() != 0 {
			t.Fatal("invalid request", tc.method, w.Code)
		}
	}
	syncNode()
	var site struct {
		Plan    swarmPlan
		Reports map[string]swarmObservation
		Groups  map[string][2]string
		Catalog []swarm.Capability
	}
	state := f.request(t, "GET", endpoint, f.admin, nil)
	if state.Code != 200 || json.Unmarshal(state.Body.Bytes(), &site) != nil || site.Plan.Revision != 1 || len(site.Plan.Cards) != 1 ||
		len(site.Plan.Cards[0].Services) != 12 || site.Groups["fulfillment"][0] != "履约核算" || len(site.Catalog) != catalog.Total {
		t.Fatal("missing control UI data or assignment")
	}
	report := site.Reports[card.Node]
	if len(report.Counts) != 12 || report.Counts["fulfillment-receipts"] != 3 || len(report.Failures) != 0 || report.Checks == 0 {
		t.Fatal("failed or rejected requests counted as successful", report.Counts, report.Failures)
	}
	history := f.request(t, "GET", endpoint+"?view=read-history&node=edge-01", f.admin, nil)
	if history.Code != 200 || strings.Contains(history.Body.String(), "private-marker") || strings.Contains(history.Body.String(), "PO-0413") ||
		!strings.Contains(history.Body.String(), `"reason":"invalid_filter"`) || !strings.Contains(history.Body.String(), `"reason":"revision_mismatch"`) {
		t.Fatal("missing failure history or query retained", history.Code)
	}
	publish(1, []swarmCard{}, 200)
	syncNode()
	if w := visit("GET", filtered); w.Code == 200 || w.Header().Get("Content-Language") != "" {
		t.Fatal("withdrawn resource still served")
	}
}
