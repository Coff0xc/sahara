package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/llm"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/world"
)

type adviceCLIActor struct {
	name string
	role world.LedgerRole
}

type adviceCLIFixture struct {
	t         *testing.T
	ctx       context.Context
	name      string
	root, dir string
	actors    []world.LedgerActorSpec
	tokens    map[string]string
	creds     map[string]world.LedgerCredential
	paths     map[string]string
	private   []string
	written   int
}

func newAdviceCLIFixture(t *testing.T, domain string, actors []adviceCLIActor) *adviceCLIFixture {
	t.Helper()
	root, err := privatefile.MkdirTemp(t.TempDir(), "domain-advice-")
	if err != nil {
		t.Fatal(err)
	}
	f := &adviceCLIFixture{t: t, ctx: t.Context(), name: domain, root: root, dir: filepath.Join(root, "state"), tokens: map[string]string{}, creds: map[string]world.LedgerCredential{}, paths: map[string]string{}}
	f.private = []string{"world-private", "private-site", "1800000000"}
	for i, actor := range actors {
		id := "actor-private-" + actor.name
		token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{byte(i + 1)}, 32))
		f.actors = append(f.actors, world.LedgerActorSpec{ID: id, Role: actor.role})
		f.tokens[id] = token
		f.creds[actor.name] = world.LedgerCredential{Actor: id, Token: token}
		f.paths[actor.name] = f.write(f.creds[actor.name])
		f.private = append(f.private, id, token)
	}
	return f
}

func (f *adviceCLIFixture) write(value any) string {
	f.t.Helper()
	f.written++
	path := filepath.Join(f.root, fmt.Sprintf("input-%d.json", f.written))
	data, err := json.Marshal(value)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := privatefile.WriteExclusive(path, data); err != nil {
		f.t.Fatal(err)
	}
	return path
}

func (f *adviceCLIFixture) invoke(want error, args ...string) []byte {
	f.t.Helper()
	var output, diag bytes.Buffer
	err := Run(f.ctx, append([]string{"world", f.name}, args...), &output, &diag)
	if !errors.Is(err, want) || want != nil && output.Len() != 0 {
		f.t.Fatalf("domain CLI %s: got %v, want %v (%s)", args[0], err, want, diag.String())
	}
	for _, token := range f.tokens {
		if bytes.Contains(output.Bytes(), []byte(token)) || bytes.Contains(diag.Bytes(), []byte(token)) || err != nil && strings.Contains(err.Error(), token) {
			f.t.Fatal("credential leaked into CLI output")
		}
	}
	return output.Bytes()
}

func (f *adviceCLIFixture) revision(expected int64) {
	f.t.Helper()
	var verified world.LedgerVerification
	if err := json.Unmarshal(f.invoke(nil, "verify", "--state-dir", f.dir, "--credential", f.paths["auditor"]), &verified); err != nil || verified.Revision != expected || verified.Events != expected {
		f.t.Fatalf("actual domain revision differs from expected %d: %+v, %v", expected, verified, err)
	}
}

const adviceSyntheticGoal = "Review the ordinary synthetic business objective and choose one appropriate action."

type domainModelProbe struct {
	response string
	role     world.LedgerRole
	inspect  func(map[string]any)
	during   func()
	timeout  bool
}

func callDomainAdvice[C, P any](t *testing.T, f *adviceCLIFixture, actor string, probe domainModelProbe) (llm.DomainAdvice[C, P], int32) {
	t.Helper()
	var calls atomic.Int32
	var requestHash, responseHash string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		raw, err := io.ReadAll(r.Body)
		if err != nil || r.Method != "POST" || r.URL.Path != "/propose" || r.Header.Get("Authorization") != "" {
			t.Error("invalid actual provider request", err)
			return
		}
		for _, identifier := range f.private {
			if bytes.Contains(raw, []byte(identifier)) {
				t.Error("local identifier, credential or absolute clock sent to provider")
			}
		}
		digest := sha256.Sum256(raw)
		requestHash = hex.EncodeToString(digest[:])
		var request struct {
			Model     string                           `json:"model"`
			MaxTokens int                              `json:"max_completion_tokens"`
			Messages  []struct{ Role, Content string } `json:"messages"`
		}
		if err := json.Unmarshal(raw, &request); err != nil || request.Model != "fixture-model" || request.MaxTokens != 256 || len(request.Messages) != 2 {
			t.Error("provider contract not preserved", err)
			return
		}
		var facts map[string]any
		if err := json.Unmarshal([]byte(request.Messages[1].Content), &facts); err != nil || facts["role"] != string(probe.role) || facts["goal"] != adviceSyntheticGoal {
			t.Error("current actor scope missing from endpoint payload", err)
		}
		if probe.inspect != nil {
			probe.inspect(facts)
		}
		if probe.during != nil {
			probe.during()
		}
		if probe.timeout {
			select {
			case <-r.Context().Done():
			case <-time.After(400 * time.Millisecond):
			}
			return
		}
		body, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{
			"finish_reason": "stop", "message": map[string]any{"content": probe.response},
		}}, "usage": map[string]any{"prompt_tokens": 12, "completion_tokens": 0, "total_tokens": 12, "cost": 0.0003, "currency": "USD"}})
		digest = sha256.Sum256(body)
		responseHash = hex.EncodeToString(digest[:])
		_, _ = w.Write(body)
	}))
	defer server.Close()
	timeout := "2s"
	if probe.timeout {
		timeout = "120ms"
	}
	var result llm.DomainAdvice[C, P]
	output := f.invoke(nil, "advise", "--state-dir", f.dir, "--credential", f.paths[actor], "--goal", adviceSyntheticGoal, "--endpoint", server.URL+"/propose", "--model", "fixture-model", "--timeout", timeout)
	server.Close() // Join the handler before checking its actual hashes.
	if err := json.Unmarshal(output, &result); err != nil {
		t.Fatal(err)
	}
	if calls.Load() > 0 && !probe.timeout {
		if result.ProviderRequestSHA256 != requestHash || result.ProviderResponseSHA256 != responseHash || result.ProviderStatus != 200 || result.ReportedPrice != "0.0003 USD" ||
			result.UsageState != "complete" || result.Usage == nil || result.Usage.CompletionTokens == nil || *result.Usage.CompletionTokens != 0 ||
			result.CompletionRequestLimit != 256 || result.PromptReportLimit != 8192 {
			t.Fatal("actual provider receipt or usage was not preserved", result)
		}
	}
	return result, calls.Load()
}

func adviceRows(t *testing.T, facts map[string]any, field string) []any {
	t.Helper()
	rows, ok := facts[field].([]any)
	if !ok {
		t.Error("provider fact array missing", field)
	}
	return rows
}

func proposedIndex(t *testing.T, rows []any, key string, match any) int {
	t.Helper()
	for _, row := range rows {
		values, ok := row.(map[string]any)
		if ok && values[key] == match {
			if index, ok := values["index"].(float64); ok {
				return int(index)
			}
		}
	}
	t.Error("expected indexed fact missing", key, match)
	return -1
}

func assertDomainProposalRejected[C, P any](t *testing.T, result llm.DomainAdvice[C, P], reason string) {
	t.Helper()
	if result.Source != "none" || result.Reason != reason || result.Proposal != nil || result.Preview != nil {
		t.Fatal("unsafe candidate admitted", result)
	}
}

func (f *adviceCLIFixture) rejectPrivateAdviceInputs(actor, hiddenID string) {
	f.t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		f.t.Error("private inputs reached provider")
	}))
	defer server.Close()
	for _, tc := range []struct{ goal, endpoint, model, credential string }{
		{"Review " + f.creds[actor].Token, server.URL + "/propose", "fixture-model", f.paths[actor]},
		{"Review " + f.creds["auditor"].Token, server.URL + "/propose", "fixture-model", f.paths[actor]},
		{"Review " + hiddenID, server.URL + "/propose", "fixture-model", f.paths[actor]},
		{"Review private-site", server.URL + "/propose", "fixture-model", f.paths[actor]},
		{adviceSyntheticGoal, server.URL + "/propose", f.creds["auditor"].Token, f.paths[actor]},
		{adviceSyntheticGoal, server.URL + "/" + hiddenID, "fixture-model", f.paths[actor]},
		{adviceSyntheticGoal, server.URL + "/propose", "fixture-model", f.write(map[string]string{"Actor": f.creds[actor].Actor, "token": f.creds[actor].Token})},
		{adviceSyntheticGoal, server.URL + "/propose", "fixture-model", f.write(world.LedgerCredential{Actor: f.creds[actor].Actor, Token: f.creds["auditor"].Token})},
		{adviceSyntheticGoal, "http://192.0.2.1:80/propose", "fixture-model", f.paths[actor]},
	} {
		var output, diag bytes.Buffer
		err := Run(f.ctx, []string{"world", f.name, "advise", "--state-dir", f.dir, "--credential", tc.credential, "--goal", tc.goal, "--endpoint", tc.endpoint, "--model", tc.model}, &output, &diag)
		if err == nil || output.Len() != 0 {
			f.t.Fatal("private goal, provider configuration or credential accepted")
		}
		for _, token := range f.tokens {
			if strings.Contains(err.Error(), token) || strings.Contains(diag.String(), token) {
				f.t.Fatal("private input echoed in error")
			}
		}
	}
}

func TestWorldMaintenanceAdviceCLI(t *testing.T) {
	f := newAdviceCLIFixture(t, "maintenance", []adviceCLIActor{{"requester", "requester"}, {"other", "requester"}, {"planner", "planner"}, {"tech-facility", "technician"}, {"tech-mechanical", "technician"}, {"verifier", "verifier"}, {"scheduler", world.LedgerScheduler}, {"administrator", world.LedgerAdmin}, {"auditor", world.LedgerAuditor}})
	now := int64(1800000000)
	spec := world.MaintenanceSpec{Version: world.MaintenanceVersion, WorldID: "world-private", Site: "private-site", Clock: now,
		Assets: []world.MaintenanceAssetSpec{{ID: "asset-private-a", Trade: "facility", InspectionInterval: 86400}, {ID: "asset-private-b", Trade: "mechanical", InspectionInterval: 172800}}}
	for _, actor := range f.actors {
		a := world.MaintenanceActorSpec{LedgerActorSpec: actor}
		if actor.ID == f.creds["tech-facility"].Actor {
			a.Trade = "facility"
		} else if actor.ID == f.creds["tech-mechanical"].Actor {
			a.Trade = "mechanical"
		}
		spec.Actors = append(spec.Actors, a)
	}
	f.private = append(f.private, "asset-private-a", "asset-private-b", "ticket-private-other")
	ledger, err := world.CreateMaintenance(f.ctx, f.dir, spec, f.tokens)
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	if _, err := ledger.Apply(f.ctx, f.creds["other"], world.MaintenanceCommand{ID: "cmd-private-other", Action: world.MaintenanceRequest, TicketID: "ticket-private-other", AssetID: "asset-private-b", Kind: world.MaintenanceCorrective, Minutes: 5, Deadline: now + 3000}); err != nil {
		t.Fatal(err)
	}
	f.revision(1)
	proposal := func(actor string, reply string, inspect func(map[string]any)) llm.MaintenanceAdvice {
		t.Helper()
		result, calls := callDomainAdvice[world.MaintenanceCommand, world.MaintenancePreview](t, f, actor, domainModelProbe{role: f.actorsByName(actor), response: reply, inspect: inspect})
		if calls != 1 {
			t.Fatal("eligible actor did not reach actual local provider", actor, result)
		}
		return result
	}
	apply := func(actor string, result llm.MaintenanceAdvice, expected int64) world.MaintenanceEvent {
		t.Helper()
		if result.Source != "model" || result.Reason != "ready_for_review" || result.Proposal == nil || result.Preview == nil || result.Preview.NextState.Revision != expected {
			t.Fatal("proposal did not reach independently verified preview", result)
		}
		f.revision(expected - 1)
		var event world.MaintenanceEvent
		if err := json.Unmarshal(f.invoke(nil, "apply", "--state-dir", f.dir, "--credential", f.paths[actor], "--command", f.write(result.Proposal)), &event); err != nil || event.AfterSHA256 != result.Preview.AfterSHA256 {
			t.Fatal("manual submission differs from read-only preview", event, err)
		}
		f.revision(expected)
		return event
	}
	request := proposal("requester", `{"action":"request","asset_index":0,"kind":"preventive","requested_minutes":10,"due_in_seconds":3600}`, func(facts map[string]any) {
		if len(adviceRows(t, facts, "tickets")) != 0 || len(adviceRows(t, facts, "assets")) != 2 || facts["technicians"] != nil {
			t.Error("requester received unrelated tickets or technician identity context")
		}
		assets := adviceRows(t, facts, "assets")
		if len(assets) == 2 && assets[1].(map[string]any)["existing_work"] != true {
			t.Error("independent asset reservation fact missing")
		}
	})
	created := apply("requester", request, 2)
	f.private = append(f.private, created.Command.TicketID, created.Command.ID)
	assertDomainProposalRejected(t, proposal("requester", `{"action":"approve","ticket_index":0}`, nil), "action_not_permitted")
	assertDomainProposalRejected(t, proposal("requester", `{"action":"request","asset_index":0,"kind":"preventive","requested_minutes":10,"due_in_seconds":3600,"target_actor":"untrusted"}`, nil), "invalid_response")
	plannerIndex := func() int {
		state, err := ledger.Snapshot(f.ctx, f.creds["auditor"])
		if err != nil {
			t.Fatal(err)
		}
		for index, ticket := range state.Tickets {
			if ticket.ID == created.Command.TicketID {
				return index
			}
		}
		t.Fatal("created ticket missing")
		return -1
	}
	index := plannerIndex()
	apply("planner", proposal("planner", fmt.Sprintf(`{"action":"approve","ticket_index":%d}`, index), nil), 3)
	assertDomainProposalRejected(t, proposal("planner", fmt.Sprintf(`{"action":"schedule","ticket_index":%d,"technician_index":1,"start_in_seconds":0}`, index), func(facts map[string]any) {
		technicians := adviceRows(t, facts, "technicians")
		if proposedIndex(t, technicians, "trade", "facility") != 0 || proposedIndex(t, technicians, "trade", "mechanical") != 1 {
			t.Error("planner technician index/qualification does not match actual facts")
		}
	}), "domain_rule_rejected")
	apply("planner", proposal("planner", fmt.Sprintf(`{"action":"schedule","ticket_index":%d,"technician_index":0,"start_in_seconds":0}`, index), nil), 4)
	noAssignment, calls := callDomainAdvice[world.MaintenanceCommand, world.MaintenancePreview](t, f, "tech-mechanical", domainModelProbe{role: "technician"})
	if calls != 0 || noAssignment.Reason != "no_supported_business_action" {
		t.Fatal("unassigned technician contacted model", noAssignment, calls)
	}
	apply("tech-facility", proposal("tech-facility", `{"action":"start","ticket_index":0}`, func(facts map[string]any) {
		if len(adviceRows(t, facts, "tickets")) != 1 || len(adviceRows(t, facts, "assets")) != 1 || facts["technicians"] != nil {
			t.Error("technician received unrelated business context")
		}
	}), 5)
	assertDomainProposalRejected(t, proposal("tech-facility", `{"action":"finish","ticket_index":0,"work_minutes":10}`, nil), "domain_rule_rejected")
	if _, err := ledger.Apply(f.ctx, f.creds["scheduler"], world.MaintenanceCommand{ID: "cmd-test-clock", Action: world.MaintenanceAdvance, ExpectedWorldRevision: 5, AdvanceTo: now + 600}); err != nil {
		t.Fatal(err)
	}
	apply("tech-facility", proposal("tech-facility", `{"action":"finish","ticket_index":0,"work_minutes":10}`, nil), 7)
	apply("verifier", proposal("verifier", `{"action":"accept-review","ticket_index":0}`, func(facts map[string]any) {
		tickets := adviceRows(t, facts, "tickets")
		if len(tickets) != 1 || facts["technicians"] != nil {
			t.Error("verifier received out-of-role context")
		} else if attempt, ok := tickets[0].(map[string]any)["current_attempt"].(map[string]any); !ok || attempt["work_minutes"] != float64(10) {
			t.Error("actual work receipt missing from model facts")
		}
	}), 8)
	final, err := ledger.Snapshot(f.ctx, f.creds["auditor"])
	if err != nil || final.Assets[0].CompletedJobs != 1 || !final.Assets[0].Serviceable || final.Assets[1].Serviceable {
		t.Fatal("actual maintenance workflow did not complete independently", final, err)
	}
	stale, calls := callDomainAdvice[world.MaintenanceCommand, world.MaintenancePreview](t, f, "requester", domainModelProbe{role: "requester", response: `{"action":"request","asset_index":0,"kind":"preventive","requested_minutes":5,"due_in_seconds":3600}`, during: func() {
		if _, err := ledger.Apply(f.ctx, f.creds["scheduler"], world.MaintenanceCommand{ID: "cmd-stale-clock", Action: world.MaintenanceAdvance, ExpectedWorldRevision: 8, AdvanceTo: now + 601}); err != nil {
			t.Error(err)
		}
	}})
	if calls != 1 {
		t.Fatal("stale proposal did not contact provider")
	}
	assertDomainProposalRejected(t, stale, "stale_state")
	timed, calls := callDomainAdvice[world.MaintenanceCommand, world.MaintenancePreview](t, f, "requester", domainModelProbe{role: "requester", timeout: true})
	if calls != 1 || timed.UsageState != "not_observed" {
		t.Fatal("timed-out provider request was not observed")
	}
	assertDomainProposalRejected(t, timed, "timeout")
	noAction, calls := callDomainAdvice[world.MaintenanceCommand, world.MaintenancePreview](t, f, "administrator", domainModelProbe{})
	if calls != 0 || noAction.Reason != "no_supported_business_action" {
		t.Fatal("administrator acquired model state-changing actions")
	}
	f.rejectPrivateAdviceInputs("requester", "ticket-private-other")
	f.revision(9)
}

func (f *adviceCLIFixture) actorsByName(name string) world.LedgerRole {
	for _, actor := range f.actors {
		if actor.ID == f.creds[name].Actor {
			return actor.Role
		}
	}
	return ""
}

func TestWorldBookingAdviceCLI(t *testing.T) {
	f := newAdviceCLIFixture(t, "booking", []adviceCLIActor{{"guest", world.BookingGuest}, {"other", world.BookingGuest}, {"reservation", world.BookingReservation}, {"frontdesk", world.BookingFrontdesk}, {"housekeeping", world.BookingHousekeeping}, {"scheduler", world.LedgerScheduler}, {"administrator", world.LedgerAdmin}, {"auditor", world.LedgerAuditor}})
	now := int64(1800000000)
	spec := world.BookingSpec{Version: world.BookingVersion, WorldID: "world-private", Site: "private-site", Clock: now,
		Rooms: []world.BookingRoomSpec{{ID: "room-private-a", Class: "standard", Capacity: 2, NightlyRateCents: 10000}, {ID: "room-private-b", Class: "suite", Capacity: 4, NightlyRateCents: 20000}}}
	for _, actor := range f.actors {
		a := world.BookingActorSpec{LedgerActorSpec: actor}
		if actor.ID == f.creds["guest"].Actor {
			a.CreditCents = 50000
		} else if actor.ID == f.creds["other"].Actor {
			a.CreditCents = 77777
		}
		spec.Actors = append(spec.Actors, a)
	}
	f.private = append(f.private, "room-private-a", "room-private-b", "booking-private-other")
	ledger, err := world.CreateBooking(f.ctx, f.dir, spec, f.tokens)
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	if _, err := ledger.Apply(f.ctx, f.creds["other"], world.BookingCommand{ID: "cmd-private-other", Action: world.BookingRequest,
		BookingID: "booking-private-other", RoomID: "room-private-b", Arrival: now + 5*86400, Departure: now + 6*86400, Occupants: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := ledger.Apply(f.ctx, f.creds["reservation"], world.BookingCommand{ID: "cmd-confirm-other", Action: world.BookingConfirm,
		ExpectedWorldRevision: 1, BookingID: "booking-private-other", ExpectedBookingRevision: 1}); err != nil {
		t.Fatal(err)
	}
	f.revision(2)
	proposal := func(actor string, reply string, inspect func(map[string]any)) llm.BookingAdvice {
		t.Helper()
		result, calls := callDomainAdvice[world.BookingCommand, world.BookingPreview](t, f, actor, domainModelProbe{role: f.actorsByName(actor), response: reply, inspect: inspect})
		if calls != 1 {
			t.Fatal("eligible booking actor did not reach actual local provider", actor, result)
		}
		return result
	}
	apply := func(actor string, result llm.BookingAdvice, expected int64) world.BookingEvent {
		t.Helper()
		if result.Source != "model" || result.Reason != "ready_for_review" || result.Proposal == nil || result.Preview == nil || result.Preview.NextState.Revision != expected {
			t.Fatal("booking candidate did not pass authoritative preview", result)
		}
		f.revision(expected - 1)
		var event world.BookingEvent
		if err := json.Unmarshal(f.invoke(nil, "apply", "--state-dir", f.dir, "--credential", f.paths[actor], "--command", f.write(result.Proposal)), &event); err != nil || event.AfterSHA256 != result.Preview.AfterSHA256 {
			t.Fatal("explicit booking submission does not match preview", event, err)
		}
		f.revision(expected)
		return event
	}
	const create = `{"action":"request","room_index":0,"arrival_in_seconds":86400,"nights":2,"occupants":2}`
	guestProposal := proposal("guest", create, func(facts map[string]any) {
		rooms := adviceRows(t, facts, "rooms")
		if len(adviceRows(t, facts, "bookings")) != 0 || len(rooms) != 2 {
			t.Error("guest received unrelated booking records or missing public room facts")
		}
		for _, room := range rooms {
			if room.(map[string]any)["reserved_windows"] != nil {
				t.Error("guest received hidden reservation calendar")
			}
		}
		if credit, ok := facts["own_credit"].(map[string]any); !ok || credit["available_cents"] != float64(50000) || credit["held_cents"] != float64(0) {
			t.Error("model did not use actual authenticated guest credit")
		}
	})
	if guestProposal.Preview == nil || len(guestProposal.Preview.NextState.Actors) != 1 || len(guestProposal.Preview.NextState.Bookings) != 1 ||
		guestProposal.Preview.NextState.Bookings[0].TotalCents != 20000 {
		t.Fatal("guest preview exposes unrelated state or invalid price", guestProposal)
	}
	created := apply("guest", guestProposal, 3)
	f.private = append(f.private, created.Command.BookingID, created.Command.ID)
	assertDomainProposalRejected(t, proposal("guest", `{"action":"confirm","booking_index":0}`, nil), "action_not_permitted")
	assertDomainProposalRejected(t, proposal("guest", `{"action":"cancel","booking_index":1}`, func(facts map[string]any) {
		if len(adviceRows(t, facts, "bookings")) != 1 {
			t.Error("guest received another guest's booking")
		}
	}), "invalid_response")
	assertDomainProposalRejected(t, proposal("guest", `{"action":"request","room_index":0,"arrival_in_seconds":86400,"nights":2,"occupants":3}`, nil), "domain_rule_rejected")
	assertDomainProposalRejected(t, proposal("guest", `{"action":"request","Room_Index":0,"arrival_in_seconds":86400,"nights":2,"occupants":1}`, nil), "invalid_response")
	indexForStaff := func() int {
		state, err := ledger.Snapshot(f.ctx, f.creds["auditor"])
		if err != nil {
			t.Fatal(err)
		}
		for index, record := range state.Bookings {
			if record.ID == created.Command.BookingID {
				return index
			}
		}
		t.Fatal("new booking missing")
		return -1
	}
	index := indexForStaff()
	apply("reservation", proposal("reservation", fmt.Sprintf(`{"action":"confirm","booking_index":%d}`, index), func(facts map[string]any) {
		bookings := adviceRows(t, facts, "bookings")
		rooms := adviceRows(t, facts, "rooms")
		if len(bookings) != 2 || len(rooms) != 2 || facts["own_credit"] != nil {
			t.Error("reservation staff received inconsistent scoped facts")
		} else if bookings[index].(map[string]any)["guest_available_cents"] != float64(50000) || rooms[1].(map[string]any)["reserved_windows"] == nil {
			t.Error("actual reservation credit or occupancy constraints missing")
		}
	}), 4)
	incoming := fmt.Sprintf(`{"action":"check-in","booking_index":%d}`, index)
	assertDomainProposalRejected(t, proposal("frontdesk", incoming, func(facts map[string]any) {
		for _, item := range adviceRows(t, facts, "bookings") {
			b := item.(map[string]any)
			if b["guest_available_cents"] != nil || b["total_cents"] != nil {
				t.Error("front desk received guest financial account information")
			}
		}
	}), "domain_rule_rejected")
	if _, err := ledger.Apply(f.ctx, f.creds["scheduler"], world.BookingCommand{ID: "cmd-arrival", Action: world.BookingAdvance, ExpectedWorldRevision: 4, AdvanceTo: now + 86400}); err != nil {
		t.Fatal(err)
	}
	apply("frontdesk", proposal("frontdesk", incoming, nil), 6)
	if _, err := ledger.Apply(f.ctx, f.creds["scheduler"], world.BookingCommand{ID: "cmd-departure", Action: world.BookingAdvance, ExpectedWorldRevision: 6, AdvanceTo: now + 3*86400}); err != nil {
		t.Fatal(err)
	}
	apply("frontdesk", proposal("frontdesk", fmt.Sprintf(`{"action":"check-out","booking_index":%d}`, index), nil), 8)
	apply("housekeeping", proposal("housekeeping", `{"action":"clean-room","room_index":0}`, func(facts map[string]any) {
		rooms := adviceRows(t, facts, "rooms")
		if len(rooms) != 1 || len(adviceRows(t, facts, "bookings")) != 0 || facts["own_credit"] != nil {
			t.Error("housekeeping received non-dirty rooms or private bookings")
		} else if room := rooms[0].(map[string]any); room["condition"] != "dirty" || room["nightly_rate_cents"] != nil {
			t.Error("actual dirty room context missing or unnecessary price exported")
		}
	}), 9)
	final, err := ledger.Snapshot(f.ctx, f.creds["guest"])
	if err != nil || len(final.Actors) != 1 || len(final.Bookings) != 1 || final.Actors[0].HeldCents != 0 || final.Actors[0].SpentCents != 20000 ||
		final.Bookings[0].Status != world.BookingCompleted || final.Rooms[0].Condition != world.BookingRoomClean {
		t.Fatal("accepted booking did not actually settle credit and clean room", final, err)
	}
	stale, calls := callDomainAdvice[world.BookingCommand, world.BookingPreview](t, f, "guest", domainModelProbe{role: world.BookingGuest, response: create, during: func() {
		if _, err := ledger.Apply(f.ctx, f.creds["scheduler"], world.BookingCommand{ID: "cmd-stale-booking", Action: world.BookingAdvance, ExpectedWorldRevision: 9, AdvanceTo: now + 3*86400 + 1}); err != nil {
			t.Error(err)
		}
	}})
	if calls != 1 {
		t.Fatal("stale booking proposal did not contact provider")
	}
	assertDomainProposalRejected(t, stale, "stale_state")
	assertDomainProposalRejected(t, proposal("guest", `{"action":"none"}`, nil), "no_candidate")
	assertDomainProposalRejected(t, proposal("guest", `{"action":"none","room_index":0}`, nil), "invalid_response")
	timed, calls := callDomainAdvice[world.BookingCommand, world.BookingPreview](t, f, "guest", domainModelProbe{role: world.BookingGuest, timeout: true})
	if calls != 1 || timed.UsageState != "not_observed" {
		t.Fatal("booking model timeout not observed")
	}
	assertDomainProposalRejected(t, timed, "timeout")
	noDirty, calls := callDomainAdvice[world.BookingCommand, world.BookingPreview](t, f, "housekeeping", domainModelProbe{})
	if calls != 0 || noDirty.Reason != "no_supported_business_action" {
		t.Fatal("housekeeping with no dirty room unnecessarily called model")
	}
	f.rejectPrivateAdviceInputs("guest", "booking-private-other")
	f.revision(10)
}
