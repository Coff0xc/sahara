package control

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

type activityHTTPResult struct {
	status int
	body   []byte
	err    error
}

func activityHTTP(client *http.Client, url, method, path, token string, body any) activityHTTPResult {
	var raw []byte
	var err error
	if body != nil {
		raw, err = json.Marshal(body)
		if err != nil {
			return activityHTTPResult{err: err}
		}
	}
	r, err := http.NewRequest(method, url+path, bytes.NewReader(raw))
	if err != nil {
		return activityHTTPResult{err: err}
	}
	r.Header.Set("Authorization", "Bearer "+token)
	r.Host = "localhost:9650"
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	res, err := client.Do(r)
	if err != nil {
		return activityHTTPResult{err: err}
	}
	defer res.Body.Close()
	raw, err = io.ReadAll(res.Body)
	return activityHTTPResult{status: res.StatusCode, body: raw, err: err}
}

func requireActivityStatus(t *testing.T, result activityHTTPResult, want int) {
	t.Helper()
	if result.err != nil || result.status != want {
		t.Fatalf("activity HTTP status=%d want=%d err=%v body=%s", result.status, want, result.err, result.body)
	}
}

func activityOperation(origin string) store.ActivityAuthorizationInput {
	return store.ActivityAuthorizationInput{Operation: uuid.NewString(), Node: "edge-01", Generation: 1, Origin: origin, Expires: time.Now().Add(3 * time.Minute).Unix()}
}

func activityObservation(grant store.ActivityAuthorization) store.ActivitySubmission {
	return store.ActivitySubmission{Authorization: grant.Operation, EventInput: enterprise.EventInput{
		Version: 2, Origin: grant.Origin, Observed: time.Now().UTC(), Clock: "unknown", Result: "success", ObjectRevision: 3,
		Observation: model.Observation{EventID: uuid.MustParse(grant.EventID), SensorID: "edge-01-http", Transport: "http", Method: "GET", Target: "status",
			SessionKey: strings.Repeat("0", 64), PeerRef: strings.Repeat("0", 24)},
	}}
}

func activityLegacy(input store.ActivitySubmission) model.Observation {
	o := input.Observation
	o.SessionKey, o.PeerRef = strings.Repeat("a", 64), strings.Repeat("b", 24)
	return o
}

func TestEnterpriseActivityIngressAuthorizationReplayAndIsolation(t *testing.T) {
	f, idp, certificate := organizationFixture(t, "https://localhost:9650")
	manager := organizationLogin(t, f, idp)
	home := configureNodeLabelDirectory(t, f, idp, manager, "enterprise-one/east/store/resident-east")
	analystKey := provisionTestOperator(t, f, operator.Analyst)
	analyst := loginTestOperator(t, f, analystKey)
	f.config.EnterprisePolicyFile = filepath.Join(f.config.StateDir, "activity-policy.json")
	f.server.Config.EnterprisePolicyFile = f.config.EnterprisePolicyFile
	policy := enterprise.SitePolicy{Format: enterprise.PolicyFormat, Binding: home, Revision: 1, From: time.Now().Add(-time.Minute), Until: time.Now().Add(time.Hour), Grants: []enterprise.SiteGrant{
		{Operator: "staff-auditor", Role: operator.Administrator, Revision: 2, Level: "site", Permissions: []enterprise.Permission{{Action: "assign", Class: "inventory"}}},
		{Operator: "test-analyst", Role: operator.Analyst, Revision: 1, Level: "site", Permissions: []enterprise.Permission{{Action: "investigate", Class: "observations"}}},
	}}
	installSitePolicy(t, f, policy)
	start := func() *httptest.Server {
		server := httptest.NewUnstartedServer(f.server.Handler)
		server.TLS = &tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS12}
		server.StartTLS()
		return server
	}
	server := start()
	defer server.Close()
	leaf, err := x509.ParseCertificate(certificate.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true, TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: "localhost", MinVersion: tls.VersionTLS12}}}
	request := func(method, path, token string, body any) activityHTTPResult {
		return activityHTTP(client, server.URL, method, path, token, body)
	}
	const authPath, inputPath, legacyPath = "/api/v1/enterprise/activity-authorizations", "/internal/v2/activity", "/internal/v1/interact"
	grantFor := func(origin string) store.ActivityAuthorization {
		t.Helper()
		operation := activityOperation(origin)
		result := request("POST", authPath, manager, operation)
		requireActivityStatus(t, result, 200)
		var grant store.ActivityAuthorization
		if json.Unmarshal(result.body, &grant) != nil || grant.Operation != operation.Operation || uuid.MustParse(grant.EventID).Version() != 7 || grant.Scope.Binding != home || grant.Issuer.Account.ID != "staff-auditor" || grant.Issuer.Policy == "" {
			t.Fatal("invalid independent grant")
		}
		repeat := request("POST", authPath, manager, operation)
		requireActivityStatus(t, repeat, 200)
		if !bytes.Equal(result.body, repeat.body) {
			t.Fatal("grant retry changed immutable authorization")
		}
		changed := operation
		changed.Expires--
		requireActivityStatus(t, request("POST", authPath, manager, changed), 409)
		return grant
	}
	readReceipt := func(result activityHTTPResult, status int, state string) enterprise.EventReceipt {
		t.Helper()
		requireActivityStatus(t, result, status)
		var receipt enterprise.EventReceipt
		if json.Unmarshal(result.body, &receipt) != nil || receipt.Status != state || receipt.ContentDigest == "" {
			t.Fatalf("invalid receipt %s", result.body)
		}
		return receipt
	}
	count := func(query string) int {
		t.Helper()
		var n int
		if err := f.server.Store.DB.QueryRowContext(t.Context(), query).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before, err := f.server.Store.Overview(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	requireActivityStatus(t, request("POST", authPath, analyst, activityOperation("inspection")), 403)
	requireActivityStatus(t, request("POST", authPath, f.node, activityOperation("inspection")), 401)
	requireActivityStatus(t, request("POST", authPath, manager, activityOperation("interaction")), 403)
	long := activityOperation("inspection")
	long.Expires = time.Now().Add(2 * time.Hour).Unix()
	requireActivityStatus(t, request("POST", authPath, manager, long), 403)
	requireActivityStatus(t, request("POST", authPath, f.admin, activityOperation("inspection")), 401)
	expiring := activityOperation("inspection")
	expiring.Expires = time.Now().Add(2 * time.Second).Unix()
	issued := request("POST", authPath, manager, expiring)
	requireActivityStatus(t, issued, 200)
	var expiresGrant store.ActivityAuthorization
	if json.Unmarshal(issued.body, &expiresGrant) != nil {
		t.Fatal("malformed expiring grant")
	}
	expiredInput := activityObservation(expiresGrant)
	if pause := time.Until(time.Unix(expiring.Expires, 0)); pause > 0 {
		time.Sleep(pause)
	}
	requireActivityStatus(t, request("POST", inputPath, f.node, expiredInput), 403)
	var acceptedInput store.ActivitySubmission
	var acceptedReceipt enterprise.EventReceipt
	for _, origin := range []string{"operations", "inspection", "test", "generation", "exercise"} {
		grant := grantFor(origin)
		input := activityObservation(grant)
		without := input
		without.Authorization = uuid.NewString()
		requireActivityStatus(t, request("POST", inputPath, f.node, without), 403)
		wrong := input
		wrong.Origin = "interaction"
		requireActivityStatus(t, request("POST", inputPath, f.node, wrong), 422)
		wrong = input
		wrong.Observation.Respond = true
		requireActivityStatus(t, request("POST", inputPath, f.node, wrong), 422)
		wrong = input
		wrong.Observation.SensorID = "different-http"
		requireActivityStatus(t, request("POST", inputPath, f.node, wrong), 403)
		receipt := readReceipt(request("POST", inputPath, f.node, input), 200, "accepted")
		if receipt.Event.Origin != origin || receipt.Event.Node != "edge-01" || receipt.Event.Zone != "office" || receipt.Event.Generation != 1 || receipt.Event.EvidenceRef != "" || receipt.Event.DecisionRef != "" || receipt.Event.Lineage == "" || receipt.Event.Received.IsZero() || receipt.Event.ID != grant.EventID {
			t.Fatal("incorrect authenticated activity envelope")
		}
		replayed := readReceipt(request("POST", inputPath, f.node, input), 200, "replayed")
		if !reflect.DeepEqual(replayed.Event, receipt.Event) || replayed.ContentDigest != receipt.ContentDigest {
			t.Fatal("exact activity retry changed authoritative receipt")
		}
		changed := input
		changed.Result = "failure"
		first := readReceipt(request("POST", inputPath, f.node, changed), 409, "quarantined")
		second := readReceipt(request("POST", inputPath, f.node, changed), 409, "quarantined")
		if first.RejectedDigest == "" || first.RejectedDigest != second.RejectedDigest || !reflect.DeepEqual(first.Event, receipt.Event) {
			t.Fatal("quarantine changed original or duplicate outcome")
		}
		got := request("GET", "/api/v1/enterprise/events/"+grant.EventID, analyst, nil)
		requireActivityStatus(t, got, 200)
		var projected enterprise.EventEnvelope
		if json.Unmarshal(got.body, &projected) != nil || !reflect.DeepEqual(projected, receipt.Event) {
			t.Fatal("production GET disagrees with durable activity receipt")
		}
		acceptedInput, acceptedReceipt = input, receipt
	}
	after, err := f.server.Store.Overview(t.Context())
	if err != nil || !reflect.DeepEqual(before["counters"], after["counters"]) || !reflect.DeepEqual(before["coverage"], after["coverage"]) || count("SELECT COUNT(*) FROM events") != 0 || count("SELECT COUNT(*) FROM alerts") != 0 || count("SELECT COUNT(*) FROM sessions") != 0 {
		t.Fatal("authorized internal activities contaminated visitor counters", err)
	}
	if n := count("SELECT COUNT(*) FROM audit WHERE action='enterprise_activity_accepted'"); n != 5 {
		t.Fatalf("accepted audit count=%d", n)
	}
	if n := count("SELECT COUNT(*) FROM audit WHERE action='enterprise_activity_quarantined'"); n != 5 {
		t.Fatalf("quarantine audit count=%d", n)
	}
	if count("SELECT COUNT(*) FROM audit WHERE action='enterprise_activity_accepted' AND (detail LIKE '%session_key%' OR detail LIKE '%peer_ref%')") != 0 {
		t.Fatal("activity audit persisted observation identifiers")
	}
	// Mutual exclusion against the unchanged legacy production observation route.
	requireActivityStatus(t, request("POST", legacyPath, f.node, activityLegacy(acceptedInput)), 409)
	legacyFirst := activityObservation(grantFor("inspection"))
	requireActivityStatus(t, request("POST", legacyPath, f.node, activityLegacy(legacyFirst)), 200)
	requireActivityStatus(t, request("POST", inputPath, f.node, legacyFirst), 409)
	requireActivityStatus(t, request("POST", legacyPath, f.node, activityLegacy(legacyFirst)), 200)
	concurrent := activityObservation(grantFor("operations"))
	ready := make(chan struct{})
	results := make(chan activityHTTPResult, 2)
	go func() { <-ready; results <- request("POST", legacyPath, f.node, activityLegacy(concurrent)) }()
	go func() { <-ready; results <- request("POST", inputPath, f.node, concurrent) }()
	close(ready)
	a, b := <-results, <-results
	if a.err != nil || b.err != nil || !((a.status == 200 && b.status == 409) || (a.status == 409 && b.status == 200)) {
		t.Fatalf("cross-version concurrent authority returned %d/%d %v/%v", a.status, b.status, a.err, b.err)
	}
	if n := count("SELECT COUNT(*) FROM audit WHERE action='enterprise_activity_accepted'") + count("SELECT COUNT(*) FROM events"); n != 7 {
		t.Fatalf("cross-version first records=%d", n)
	}
	// A replacement policy invalidates the original unused authorization.
	stale := activityObservation(grantFor("test"))
	policy.Revision++
	installSitePolicy(t, f, policy)
	requireActivityStatus(t, request("POST", inputPath, f.node, stale), 403)
	// A revoked signing session invalidates unconsumed authorization. An
	// independent analyst session and the original node are unaffected.
	revoked := activityObservation(grantFor("exercise"))
	if _, ok := f.server.operatorSessions.End(manager); !ok {
		t.Fatal("fixture manager session was not active")
	}
	requireActivityStatus(t, request("POST", inputPath, f.node, revoked), 403)
	manager = organizationLogin(t, f, idp)
	preRestart := activityObservation(grantFor("test"))
	server.Close()
	organizationRestart(t, f, f.config)
	server = start()
	defer server.Close()
	analyst = loginTestOperator(t, f, analystKey)
	requireActivityStatus(t, request("POST", inputPath, f.node, preRestart), 403)
	replay := readReceipt(request("POST", inputPath, f.node, acceptedInput), 200, "replayed")
	if !reflect.DeepEqual(replay.Event, acceptedReceipt.Event) {
		t.Fatal("restart changed durable receipt")
	}
	got := request("GET", "/api/v1/enterprise/events/"+acceptedReceipt.Event.ID, analyst, nil)
	requireActivityStatus(t, got, 200)
	// A separately bound site with the same node name and independent
	// credential cannot accept or retrieve the first site's event grant.
	other := newControlFixtureWithConfig(t, func(c *config.Config) { c.EnterpriseSite = "enterprise-two/east/store/resident-west" })
	change := enterprise.DirectoryChange{Operation: "bind", Approval: "synthetic-confirmation", Assignments: []enterprise.Assignment{{Node: "edge-01", Generation: 1, Zone: "office"}}}
	preview := other.request(t, "POST", "/api/v1/enterprise/inventory/preview", other.admin, change)
	var inventory enterprise.Inventory
	if preview.Code != 200 || json.Unmarshal(preview.Body.Bytes(), &inventory) != nil || inventory.Digest == "" {
		t.Fatal("second private site binding preview failed")
	}
	change.Digest = inventory.Digest
	if bound := other.request(t, "PUT", "/api/v1/enterprise/inventory", other.admin, change); bound.Code != 200 {
		t.Fatal("second private site binding failed")
	}
	secondSite := httptest.NewServer(other.server.Handler)
	defer secondSite.Close()
	requireActivityStatus(t, activityHTTP(client, secondSite.URL, "POST", inputPath, other.node, acceptedInput), 403)
	requireActivityStatus(t, activityHTTP(client, secondSite.URL, "GET", "/api/v1/enterprise/events/"+acceptedReceipt.Event.ID, other.admin, nil), 404)
	// Rotate through the production registry. Neither the expired original
	// credential nor an authenticated new-generation node inherits the grant.
	rotated, err := f.server.Registry.Credential(t.Context(), "edge-01", 1, true)
	if err != nil || rotated["sensor_token"] == nil {
		t.Fatal("fixture node rotation failed", err)
	}
	requireActivityStatus(t, request("POST", inputPath, f.node, acceptedInput), 401)
	requireActivityStatus(t, request("POST", inputPath, rotated["sensor_token"].(string), acceptedInput), 403)
	if ok, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !ok {
		t.Fatal("durable audit chain failed", err)
	}
	t.Logf("five approved origins, five identical quarantines, no visitor accounting, v1/v2 concurrent %d/%d, expiration/policy change/session revocation/restart unconsumed denial, signed exact replay after restart, independent site and generation isolation", a.status, b.status)
}
