package control

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

func queueCase(t *testing.T, f *controlFixture) casework.Case {
	t.Helper()
	registered, ok, err := f.server.Registry.Authenticate(t.Context(), f.node)
	if err != nil || !ok {
		t.Fatal("fixture registration")
	}
	event := uuid.New()
	obs := model.Observation{EventID: event, SensorID: registered.ID + "-http", Transport: "http", SessionKey: strings.Repeat("a", 64), PeerRef: strings.Repeat("b", 24), Target: "config", Method: "GET", Respond: true}
	if got := f.request(t, "POST", "/internal/v1/interact", f.node, obs); got.Code != 200 {
		t.Fatal(got.Code, got.Body.String())
	}
	record, err := f.server.Store.OpenCase(t.Context(), event.String())
	if err != nil {
		t.Fatal(err)
	}
	return record
}

func TestCaseQueueLifecycleAndRoleChecks(t *testing.T) {
	f := newControlFixture(t)
	record := queueCase(t, f)
	queueCase(t, f)
	const queue = "/api/v1/case-queue"
	path := "/api/v1/cases/" + record.ID + "/assignments"
	request := func(method, url, token string, input any, status int, out any) string {
		t.Helper()
		r := f.request(t, method, url, token, input)
		if r.Code != status {
			t.Fatalf("%s %s: want %d, got %d %s", method, url, status, r.Code, r.Body.String())
		}
		if status == 200 && r.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("queue is cacheable")
		}
		if out != nil {
			if err := json.Unmarshal(r.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
		return r.Body.String()
	}
	list := func(token, query string, total int) store.CaseQueuePage {
		t.Helper()
		var result store.CaseQueuePage
		request("GET", queue+query, token, nil, 200, &result)
		if result.Total != total {
			t.Fatalf("%s: expected %d, got %d", query, total, result.Total)
		}
		return result
	}
	admin := f.admin
	initial := list(admin, "?scope=unassigned&status=open&limit=1", 2)
	next := list(admin, "?scope=unassigned&status=open&limit=1&offset=1", 2)
	if len(initial.Items) != 1 || len(next.Items) != 1 || initial.Items[0].CaseID == next.Items[0].CaseID || !initial.Items[0].Retained {
		t.Fatal("pagination")
	}
	analyst := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Analyst))
	auditor := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Auditor))
	for _, target := range []string{queue, path} {
		request("GET", target, auditor, nil, 403, nil)
	}
	request("POST", path, auditor, map[string]string{}, 403, nil)
	request("GET", queue, f.node, nil, 401, nil)
	for _, raw := range []string{"?scope=mine&owner=other", "?scope=unassigned&owner=other", "?limit=101", "?offset=-1", "?status=other", "?status=open&status=closed", "?unexpected=x"} {
		request("GET", queue+raw, admin, nil, 422, nil)
	}
	before := request("GET", "/api/v1/cases/"+record.ID, admin, nil, 200, nil)
	input := func(action string, v int, owner string) store.AssignmentInput {
		return store.AssignmentInput{Action: action, Operation: uuid.NewString(), Expected: new(v), Assignee: owner}
	}
	send := func(token string, in store.AssignmentInput, want int) string {
		t.Helper()
		return request("POST", path, token, in, want, nil)
	}
	send(admin, store.AssignmentInput{Operation: uuid.NewString(), Action: "claim"}, 422)
	send(admin, input("assign", 0, "test-auditor"), 422)
	send(admin, input("assign", 0, "missing"), 422)
	send(admin, input("release", 0, ""), 409)
	send(admin, input("reopen", 0, ""), 409)
	claim := input("claim", 0, "")
	receipt := send(analyst, claim, 200)
	if send(analyst, claim, 200) != receipt {
		t.Fatal("retry receipt changed")
	}
	send(admin, claim, 409)
	altered := claim
	altered.Action = "close"
	send(analyst, altered, 409)
	list(analyst, "?scope=mine", 1)
	list(admin, "?scope=mine", 0)
	send(admin, input("claim", 1, ""), 409)
	send(admin, input("close", 0, ""), 409)
	send(analyst, input("release", 1, ""), 200)
	send(admin, input("claim", 2, ""), 200)
	list(admin, "?scope=mine", 1)
	send(admin, input("assign", 3, "test-analyst"), 200)
	list(admin, "?owner=test-analyst", 1)
	send(analyst, input("close", 4, ""), 200)
	list(admin, "?status=closed", 1)
	var desk struct {
		Watch []watchCase `json:"watch"`
	}
	page := f.request(t, "GET", "/api/v1/overview", admin, nil)
	if err := json.Unmarshal(page.Body.Bytes(), &desk); err != nil || len(desk.Watch) != 1 || desk.Watch[0].ID == record.ID || desk.Watch[0].Event == "" {
		t.Fatal("closed case still in shift queue or anchor missing", desk, err)
	}
	send(admin, input("release", 5, ""), 409)
	send(admin, input("reopen", 5, ""), 200)
	list(admin, "?scope=unassigned", 2)
	page = f.request(t, "GET", "/api/v1/overview", admin, nil)
	if err := json.Unmarshal(page.Body.Bytes(), &desk); err != nil || len(desk.Watch) != 2 {
		t.Fatal("reopened case missing", err, desk)
	}
	found := false
	for _, c := range desk.Watch {
		if c.ID == record.ID && c.LastAction == "reopen" {
			found = true
		}
	}
	if !found {
		t.Fatal("missing previous assignment action", desk.Watch)
	}
	if send(analyst, claim, 200) != receipt {
		t.Fatal("late receipt changed")
	}
	var history store.AssignmentHistory
	request("GET", path+"?offset=1&limit=2", analyst, nil, 200, &history)
	if history.Current.Version != 6 || len(history.Items) != 2 || history.Items[0].Version != 5 || history.Items[1].Action != "assign" {
		t.Fatal(history)
	}
	if after := request("GET", "/api/v1/cases/"+record.ID, admin, nil, 200, nil); before != after {
		t.Fatal("queue modified evidence")
	}
	if _, err := f.server.operatorRegistry().Apply(t.Context(), operator.Mutation{ID: "test-analyst", Action: "suspend", Revision: 1}, time.Now()); err != nil {
		t.Fatal(err)
	}
	send(admin, input("assign", 6, "test-analyst"), 422)
	request("GET", queue, analyst, nil, 401, nil)
	d := filepath.Join(t.TempDir(), "test-keys")
	if err := privatefile.Mkdir(d); err != nil {
		t.Fatal(err)
	}
	if _, err := f.server.operatorRegistry().Apply(t.Context(), operator.Mutation{ID: "expired", Action: "create", Role: operator.Analyst, Output: filepath.Join(d, "test.token"), Lifetime: time.Hour, Password: []byte(testOperatorPass)}, time.Now().Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	send(admin, input("assign", 6, "expired"), 422)
	if body := request("GET", queue, admin, nil, 200, nil); !strings.Contains(body, `"analysts":[]`) {
		t.Fatal("inactive analyst listed")
	}
	var count int
	if err := f.server.Store.DB.QueryRow(`SELECT count(*) FROM audit WHERE action LIKE 'case_assignment_%' AND detail LIKE '%"actor"%'`).Scan(&count); err != nil || count != 6 {
		t.Fatalf("audit count %d: %v", count, err)
	}
	if verified, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !verified {
		t.Fatal("audit chain")
	}
}

func TestCaseQueueTwoAnalystsSuspensionAndReopenedHandoff(t *testing.T) {
	f := newControlFixture(t)
	record := queueCase(t, f)
	firstKey := provisionTestOperator(t, f, operator.Analyst)
	parent := filepath.Join(t.TempDir(), "second-operator")
	if err := privatefile.Mkdir(parent); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(parent, "test.token")
	if _, err := f.server.operatorRegistry().Apply(t.Context(), operator.Mutation{
		ID: "another-analyst", Role: operator.Analyst, Action: "create", Lifetime: time.Hour,
		Output: output, Password: []byte(testOperatorPass),
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	rawKey, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	keys := map[string]string{"test-analyst": firstKey, "another-analyst": strings.TrimSpace(string(rawKey))}
	tokens := make(map[string]string, len(keys))
	for name, key := range keys {
		tokens[name] = loginTestOperator(t, f, key)
	}
	casePath := "/api/v1/cases/" + record.ID
	assignments := casePath + "/assignments"
	var session string
	if err := f.server.Store.DB.QueryRow("SELECT session_id FROM events WHERE id=?", record.Anchor).Scan(&session); err != nil {
		t.Fatal(err)
	}
	evidencePath := "/api/v1/sessions/" + session + "/evidence"
	assertStatus := func(method, path, token string, input any, expected int) *httptest.ResponseRecorder {
		t.Helper()
		response := f.request(t, method, path, token, input)
		if response.Code != expected {
			t.Fatalf("%s %s returned %d, expected %d", method, path, response.Code, expected)
		}
		return response
	}
	for _, token := range tokens {
		assertStatus("GET", casePath, token, nil, 200)
		assertStatus("POST", evidencePath, token, nil, 403)
	}
	before := assertStatus("GET", casePath, f.admin, nil, 200).Body.String()
	start := make(chan struct{})
	type outcome struct {
		name     string
		response *httptest.ResponseRecorder
	}
	results := make(chan outcome, 2)
	for name, token := range tokens {
		name, token := name, token
		go func() {
			<-start
			claim := store.AssignmentInput{Operation: uuid.NewString(), Expected: new(0), Action: "claim"}
			results <- outcome{name, f.request(t, "POST", assignments, token, claim)}
		}()
	}
	close(start)
	var winner, other string
	for range 2 {
		result := <-results
		switch result.response.Code {
		case 200:
			var claim store.AssignmentChange
			if winner != "" || json.Unmarshal(result.response.Body.Bytes(), &claim) != nil || claim.Owner != result.name || claim.Version != 1 || claim.Actor != "operator:"+result.name {
				t.Fatal("invalid or duplicate claim receipt")
			}
			winner = result.name
		case 409:
			other = result.name
		default:
			t.Fatal("unexpected concurrent claim status", result.response.Code)
		}
	}
	if winner == "" || other == "" || winner == other {
		t.Fatal("two named analysts did not produce exactly one winner")
	}
	for _, token := range tokens {
		assertStatus("GET", casePath, token, nil, 200)
		assertStatus("POST", evidencePath, token, nil, 403)
	}
	if _, err := f.server.operatorRegistry().Apply(t.Context(), operator.Mutation{ID: winner, Action: "suspend", Revision: 1}, time.Now()); err != nil {
		t.Fatal(err)
	}
	assertStatus("GET", assignments, tokens[winner], nil, 401)
	assertStatus("GET", casePath, tokens[other], nil, 200)
	apply := func(token, action, owner string, version int) {
		t.Helper()
		assertStatus("POST", assignments, token, store.AssignmentInput{Operation: uuid.NewString(), Expected: new(version), Action: action, Assignee: owner}, 200)
	}
	apply(f.admin, "assign", other, 1)
	organizationRestart(t, f, f.config)
	active := loginTestOperator(t, f, keys[other])
	var history store.AssignmentHistory
	response := assertStatus("GET", assignments, active, nil, 200)
	if json.Unmarshal(response.Body.Bytes(), &history) != nil || history.Current.Version != 2 || history.Current.Owner != other || len(history.Items) != 2 {
		t.Fatal("handoff was not restored after restart")
	}
	apply(active, "close", "", 2)
	apply(active, "reopen", "", 3)
	apply(active, "claim", "", 4)
	assertStatus("POST", evidencePath, active, nil, 403)
	response = assertStatus("GET", assignments, active, nil, 200)
	if json.Unmarshal(response.Body.Bytes(), &history) != nil || history.Current.Version != 5 || history.Current.Owner != other || history.Current.Status != "open" || len(history.Items) != 5 {
		t.Fatal("reopened case did not retain its full handoff history")
	}
	if after := assertStatus("GET", casePath, f.admin, nil, 200).Body.String(); before != after {
		t.Fatal("assignment lifecycle changed the investigation evidence")
	}
	var disclosures int
	if err := f.server.Store.DB.QueryRow("SELECT count(*) FROM audit WHERE action='evidence_accessed'").Scan(&disclosures); err != nil || disclosures != 0 {
		t.Fatal("assignment granted access to private evidence", disclosures, err)
	}
	if ok, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !ok {
		t.Fatal("assignment audit chain", err)
	}
	t.Log("two independent operator sessions competed, one received the claim, suspended ownership handed off and restored; no evidence permission changed")
}

func TestCaseQueueBrowser(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON for Playwright")
	}
	f := newControlFixture(t)
	record := queueCase(t, f)
	_, keypair, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	f.server.caseSigningKey = keypair
	key := provisionTestOperator(t, f, operator.Analyst)
	hub := httptest.NewServer(f.server.Handler)
	defer hub.Close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, "-I", "-B", "testdata/case_queue.py")
	cmd.Stdin = strings.NewReader(fmt.Sprintf("%s\n%s\n%s\n%s\n%s\n", hub.URL, f.admin, key, testOperatorPass, record.ID))
	if out, err := cmd.CombinedOutput(); err != nil {
		msg := strings.NewReplacer(f.admin, "[private]", key, "[private]", testOperatorPass, "[private]").Replace(string(out))
		t.Fatalf("browser check: %v\n%s", err, msg)
	}
}
