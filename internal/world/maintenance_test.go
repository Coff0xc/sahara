package world

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

func maintenanceFixture(t *testing.T) (*MaintenanceLedger, string, map[string]string) {
	t.Helper()
	roles := maintenanceRoles()
	spec := MaintenanceSpec{Version: MaintenanceVersion, WorldID: "world-facility", Site: "synthetic-site", Clock: 1800000000,
		Assets: []MaintenanceAssetSpec{{ID: "asset-a", Trade: "general", InspectionInterval: 86400}, {ID: "asset-b", Trade: "general", InspectionInterval: 172800}}}
	tokens := map[string]string{}
	for i, role := range roles {
		id := "actor-" + string(role)
		actor := MaintenanceActorSpec{LedgerActorSpec: LedgerActorSpec{ID: id, Role: role}}
		if role == maintenanceTechnician {
			actor.Trade = "general"
		}
		spec.Actors = append(spec.Actors, actor)
		tokens[id] = base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{byte(i + 1)}, 32))
	}
	spec.Actors = append(spec.Actors, MaintenanceActorSpec{LedgerActorSpec: LedgerActorSpec{ID: "actor-backup", Role: maintenanceTechnician}, Trade: "general"})
	tokens["actor-backup"] = base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{42}, 32))
	dir, err := privatefile.MkdirTemp(t.TempDir(), "facility-")
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := CreateMaintenance(t.Context(), dir, spec, tokens)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ledger.Close() })
	return ledger, dir, tokens
}

func TestMaintenanceDurableBusinessPathsAndRebuild(t *testing.T) {
	ledger, dir, tokens := maintenanceFixture(t)
	ctx := t.Context()
	auditor := credential(tokens, "auditor")
	snapshot := func() MaintenanceState {
		t.Helper()
		s, err := ledger.Snapshot(ctx, auditor)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	apply := func(role string, command MaintenanceCommand) MaintenanceEvent {
		t.Helper()
		before := snapshot()
		command.ExpectedWorldRevision = before.Revision
		if i, found := before.ticketIndex(command.TicketID); found {
			command.ExpectedTicketRevision = before.Tickets[i].Revision
		}
		e, err := ledger.Apply(ctx, credential(tokens, role), command)
		if err != nil {
			t.Fatalf("%s: %v", command.ID, err)
		}
		if e.Sequence != before.Revision+1 || e.BeforeSHA256 != ledgerDigest(before) || e.AfterSHA256 != ledgerDigest(snapshot()) {
			t.Fatal("receipt did not bind actual state")
		}
		return e
	}
	reject := func(role string, command MaintenanceCommand, want error) {
		t.Helper()
		before := snapshot()
		command.ExpectedWorldRevision = before.Revision
		if i, found := before.ticketIndex(command.TicketID); found {
			command.ExpectedTicketRevision = before.Tickets[i].Revision
		}
		_, err := ledger.Apply(ctx, credential(tokens, role), command)
		if !errors.Is(err, want) || !reflect.DeepEqual(before, snapshot()) {
			t.Fatalf("%s: denied command mutated state or returned %v, wanted %v", command.ID, err, want)
		}
	}
	step := func(role, id string, action MaintenanceAction) {
		apply(role, MaintenanceCommand{ID: "cmd-" + id, Action: action, TicketID: "ticket-a"})
	}
	advance := func(id string, clock int64) {
		apply("scheduler", MaintenanceCommand{ID: "cmd-" + id, Action: MaintenanceAdvance, AdvanceTo: clock})
	}
	now := snapshot().Clock
	request := MaintenanceCommand{ID: "cmd-preventive", Action: MaintenanceRequest, TicketID: "ticket-a", Kind: MaintenancePreventive, AssetID: "asset-a", Minutes: 10, Deadline: now + 7200}
	p, err := ledger.Preview(ctx, credential(tokens, "requester"), request)
	if err != nil || p.NextState.Revision != 1 || snapshot().Revision != 0 {
		t.Fatalf("preview wrote state or failed %v", err)
	}
	first := apply("requester", request)
	if first.AfterSHA256 != p.AfterSHA256 {
		t.Fatal("preview and apply differ")
	}
	reject("requester", MaintenanceCommand{ID: "cmd-denied-approve", Action: MaintenanceApprove, TicketID: "ticket-a"}, ErrLedgerPermission)
	step("planner", "approve-preventive", MaintenanceApprove)
	apply("planner", MaintenanceCommand{ID: "cmd-schedule-preventive", Action: MaintenanceSchedule, TicketID: "ticket-a", TechnicianID: "actor-technician", Start: now})
	reject("backup", MaintenanceCommand{ID: "cmd-wrong-technician", Action: MaintenanceStart, TicketID: "ticket-a"}, ErrLedgerPermission)
	step("technician", "start-preventive", MaintenanceStart)
	reject("technician", MaintenanceCommand{ID: "cmd-early-finish", Action: MaintenanceFinish, TicketID: "ticket-a", WorkMinutes: 10}, ErrLedgerRule)
	if snapshot().Assets[0].Serviceable {
		t.Fatal("asset not marked unavailable while work started")
	}
	advance("elapsed-preventive", now+600)
	apply("technician", MaintenanceCommand{ID: "cmd-finish-preventive", Action: MaintenanceFinish, TicketID: "ticket-a", WorkMinutes: 10})
	reject("technician", MaintenanceCommand{ID: "cmd-self-review", Action: MaintenanceAccept, TicketID: "ticket-a"}, ErrLedgerPermission)
	step("verifier", "accept-preventive", MaintenanceAccept)
	if s := snapshot(); !s.Assets[0].Serviceable || s.Assets[0].CompletedJobs != 1 || s.Assets[0].NextInspectionAt != now+600+86400 {
		t.Fatal("preventive maintenance did not restore asset and shift inspection")
	}
	if replay, err := ledger.Apply(ctx, credential(tokens, "requester"), first.Command); err != nil || !reflect.DeepEqual(replay, first) || snapshot().Revision != 7 {
		t.Fatalf("idempotent retry failed: %v", err)
	}
	apply("requester", MaintenanceCommand{ID: "cmd-corrective", Action: MaintenanceRequest, TicketID: "ticket-b", Kind: MaintenanceCorrective, AssetID: "asset-b", Minutes: 10, Deadline: now + 7200})
	if snapshot().Assets[1].Serviceable {
		t.Fatal("corrective request must mark asset unavailable")
	}
	apply("planner", MaintenanceCommand{ID: "cmd-approve-corrective", Action: MaintenanceApprove, TicketID: "ticket-b"})
	apply("planner", MaintenanceCommand{ID: "cmd-schedule-corrective", Action: MaintenanceSchedule, TicketID: "ticket-b", TechnicianID: "actor-technician", Start: now + 600})
	apply("requester", MaintenanceCommand{ID: "cmd-extra-preventive", Action: MaintenanceRequest, TicketID: "ticket-c", Kind: MaintenancePreventive, AssetID: "asset-a", Minutes: 15, Deadline: now + 7200})
	apply("planner", MaintenanceCommand{ID: "cmd-approve-extra", Action: MaintenanceApprove, TicketID: "ticket-c"})
	reject("planner", MaintenanceCommand{ID: "cmd-overlap", Action: MaintenanceSchedule, TicketID: "ticket-c", TechnicianID: "actor-technician", Start: now + 900}, ErrLedgerConflict)
	apply("planner", MaintenanceCommand{ID: "cmd-schedule-extra", Action: MaintenanceSchedule, TicketID: "ticket-c", TechnicianID: "actor-technician", Start: now + 1200})
	apply("planner", MaintenanceCommand{ID: "cmd-cancel-extra", Action: MaintenanceCancel, TicketID: "ticket-c"})
	apply("technician", MaintenanceCommand{ID: "cmd-start-corrective", Action: MaintenanceStart, TicketID: "ticket-b"})
	advance("elapsed-corrective", now+900)
	apply("technician", MaintenanceCommand{ID: "cmd-finish-corrective", Action: MaintenanceFinish, TicketID: "ticket-b", WorkMinutes: 5})
	apply("verifier", MaintenanceCommand{ID: "cmd-return-corrective", Action: MaintenanceReturn, TicketID: "ticket-b"})
	if s := snapshot(); s.Tickets[1].Status != MaintenanceApproved || s.Tickets[1].Attempts[0].Outcome != "returned" || s.Assets[1].Serviceable {
		t.Fatal("returned work must not restore asset")
	}
	apply("planner", MaintenanceCommand{ID: "cmd-reschedule-corrective", Action: MaintenanceSchedule, TicketID: "ticket-b", TechnicianID: "actor-technician", Start: now + 900})
	apply("technician", MaintenanceCommand{ID: "cmd-restart-corrective", Action: MaintenanceStart, TicketID: "ticket-b"})
	apply("administrator", MaintenanceCommand{ID: "cmd-revoke-active", Action: MaintenanceRevoke, TargetActor: "actor-technician"})
	if s := snapshot(); s.Tickets[1].Status != MaintenanceInterrupted || s.Assets[1].Serviceable || s.Actors[s.actorIndex("actor-technician")].Active {
		t.Fatal("active revocation did not release technician or keep asset blocked")
	}
	if _, err := ledger.Snapshot(ctx, credential(tokens, "technician")); !errors.Is(err, ErrLedgerPermission) {
		t.Fatal("revoked technician retained access")
	}
	reject("requester", MaintenanceCommand{ID: "cmd-wrong-kind", Action: MaintenanceRequest, TicketID: "ticket-d", Kind: MaintenancePreventive, AssetID: "asset-b", Minutes: 10, Deadline: now + 7200}, ErrLedgerRule)
	apply("requester", MaintenanceCommand{ID: "cmd-recovery", Action: MaintenanceRequest, TicketID: "ticket-d", Kind: MaintenanceCorrective, AssetID: "asset-b", Minutes: 5, Deadline: now + 7200})
	apply("planner", MaintenanceCommand{ID: "cmd-approve-recovery", Action: MaintenanceApprove, TicketID: "ticket-d"})
	apply("planner", MaintenanceCommand{ID: "cmd-schedule-recovery", Action: MaintenanceSchedule, TicketID: "ticket-d", TechnicianID: "actor-backup", Start: now + 900})
	apply("backup", MaintenanceCommand{ID: "cmd-start-recovery", Action: MaintenanceStart, TicketID: "ticket-d"})
	advance("elapsed-recovery", now+1200)
	apply("backup", MaintenanceCommand{ID: "cmd-finish-recovery", Action: MaintenanceFinish, TicketID: "ticket-d", WorkMinutes: 5})
	apply("verifier", MaintenanceCommand{ID: "cmd-accept-recovery", Action: MaintenanceAccept, TicketID: "ticket-d"})
	if s := snapshot(); !s.Assets[1].Serviceable || s.Assets[1].CompletedJobs != 1 || s.Assets[1].NextInspectionAt != now+172800 {
		t.Fatal("corrective recovery or inspection cadence mismatch")
	}

	// A missed booking can be replanned; a later deadline makes it terminal.
	apply("requester", MaintenanceCommand{ID: "cmd-expiry", Action: MaintenanceRequest, TicketID: "ticket-e", Kind: MaintenancePreventive, AssetID: "asset-a", Minutes: 5, Deadline: now + 2000})
	apply("planner", MaintenanceCommand{ID: "cmd-approve-expiry", Action: MaintenanceApprove, TicketID: "ticket-e"})
	apply("planner", MaintenanceCommand{ID: "cmd-schedule-expiry", Action: MaintenanceSchedule, TicketID: "ticket-e", TechnicianID: "actor-backup", Start: now + 1200})
	advance("missed-booking", now+1500)
	if s := snapshot(); s.Tickets[4].Status != MaintenanceApproved || s.Tickets[4].Attempts[0].Outcome != "voided" || !s.Assets[0].Serviceable {
		t.Fatal("missed inactive booking not released")
	}
	advance("expire-ticket", now+2000)
	if s := snapshot(); s.Tickets[4].Status != MaintenanceExpired || !s.Assets[0].Serviceable {
		t.Fatal("expired preventive booking changed serviceability")
	}
	final := snapshot()
	verified, err := ledger.Verify(ctx, auditor)
	if err != nil || verified.Events != final.Revision || verified.StateSHA256 != ledgerDigest(final) {
		t.Fatalf("replay failed: %+v %v", verified, err)
	}
	if err := ledger.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenMaintenance(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if got, err := reopened.Snapshot(ctx, auditor); err != nil || !reflect.DeepEqual(got, final) {
		t.Fatalf("reopen state mismatch %v", err)
	}
	if got, err := reopened.Verify(ctx, auditor); err != nil || got != verified {
		t.Fatalf("reopen replay mismatch %v", err)
	}
	if _, err := reopened.db.ExecContext(ctx, "UPDATE ledger_events SET event='{}' WHERE seq=2"); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.Verify(ctx, auditor); !errors.Is(err, ErrLedgerIntegrity) {
		t.Fatal("modified event was accepted")
	}
}

func TestMaintenanceConcurrentReplayAndDomainIsolation(t *testing.T) {
	ledger, dir, tokens := maintenanceFixture(t)
	ctx := t.Context()
	cred := credential(tokens, "requester")
	cmd := MaintenanceCommand{ID: "cmd-concurrent", Action: MaintenanceRequest, TicketID: "ticket-probe", Kind: MaintenancePreventive, AssetID: "asset-a", Minutes: 10, Deadline: 1800003600}
	var handles []*MaintenanceLedger
	for i := 0; i < 4; i++ {
		h, err := OpenMaintenance(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()
		handles = append(handles, h)
	}
	var wg sync.WaitGroup
	results := make(chan MaintenanceEvent, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			e, err := handles[i%len(handles)].Apply(ctx, cred, cmd)
			if err != nil {
				t.Errorf("apply: %v", err)
				return
			}
			results <- e
		}(i)
	}
	wg.Wait()
	close(results)
	var first MaintenanceEvent
	for event := range results {
		if first.Sequence == 0 {
			first = event
		} else if !reflect.DeepEqual(first, event) {
			t.Fatal("duplicate receipts differ")
		}
	}
	if got, err := ledger.Verify(ctx, credential(tokens, "auditor")); err != nil || got.Events != 1 {
		t.Fatalf("concurrent replay produced extra events: %v %+v", err, got)
	}
	// An existing database from a different domain cannot be accepted merely
	// because it shares the transaction table layout.
	otherDir, err := privatefile.MkdirTemp(t.TempDir(), "wrong-domain-")
	if err != nil {
		t.Fatal(err)
	}
	source, err := os.Open(filepath.Join(dir, maintenanceDatabase))
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	destination, err := privatefile.CreateExclusive(filepath.Join(otherDir, ledgerDatabase))
	if err != nil {
		t.Fatal(err)
	}
	_, copyErr := io.Copy(destination, source)
	if err := errors.Join(copyErr, destination.Close()); err != nil {
		t.Fatal(err)
	}
	if wrong, err := OpenLedger(ctx, otherDir); err == nil {
		wrong.Close()
		t.Fatal("maintenance file accepted as purchase")
	} else if !errors.Is(err, ErrLedgerIntegrity) {
		t.Fatal(err)
	}
}

func TestMaintenanceHTTPClientsAndStrictCommandBoundary(t *testing.T) {
	ledger, _, tokens := maintenanceFixture(t)
	server, err := ListenMaintenanceHTTP(ledger, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	clients := []*http.Client{{Transport: &http.Transport{}, Timeout: 3 * time.Second}, {Transport: &http.Transport{}, Timeout: 3 * time.Second}}
	for _, client := range clients {
		t.Cleanup(client.CloseIdleConnections)
	}
	request := func(client *http.Client, role, path, body string, status int, out any) {
		t.Helper()
		method := http.MethodGet
		if body != "" {
			method = http.MethodPost
		}
		r, err := http.NewRequestWithContext(ctx, method, "http://"+server.Address()+path, bytes.NewBufferString(body))
		if err != nil {
			t.Fatal(err)
		}
		if role != "" {
			r.Header.Set("X-World-Actor", "actor-"+role)
			r.Header.Set("Authorization", "Bearer "+tokens["actor-"+role])
		}
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		response, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		raw, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != status {
			t.Fatalf("HTTP %s expected %d got %d: %s", path, status, response.StatusCode, raw)
		}
		for _, token := range tokens {
			if bytes.Contains(raw, []byte(token)) {
				t.Fatal("credential leaked")
			}
		}
		if out != nil {
			if err := json.Unmarshal(raw, out); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, bind := range []string{"localhost:0", "0.0.0.0:0", "127.0.0.2:0", "[::]:0"} {
		if wrong, err := ListenMaintenanceHTTP(ledger, bind); err == nil {
			wrong.Close()
			t.Fatalf("unsupported bind accepted: %s", bind)
		}
	}
	base := `{"id":"cmd-http","action":"request","expected_world_revision":0,"ticket_id":"ticket-http","kind":"corrective","asset_id":"asset-a","requested_minutes":10,"deadline_unix_seconds":1800003600}`
	for _, bad := range []string{
		`{"id":"cmd-http","action":"request","ticket_id":"ticket-http","kind":"corrective","asset_id":"asset-a","requested_minutes":10,"deadline_unix_seconds":1800003600}`,
		base[:len(base)-1] + `,"expected_ticket_revision":0}`,
		base[:len(base)-1] + `,"id":"cmd-duplicate"}`,
		base[:len(base)-1] + `,"Target_Actor":"actor-backup"}`,
	} {
		request(clients[0], "requester", "/v1/apply", bad, http.StatusBadRequest, nil)
	}
	request(clients[1], "", "/v1/snapshot", "", http.StatusUnauthorized, nil)
	request(clients[0], "planner", "/v1/apply", base, http.StatusForbidden, nil)
	var preview MaintenancePreview
	request(clients[0], "requester", "/v1/preview", base, http.StatusOK, &preview)
	var state MaintenanceState
	request(clients[1], "auditor", "/v1/snapshot", "", http.StatusOK, &state)
	if state.Revision != 0 || !state.Assets[0].Serviceable {
		t.Fatal("preview mutated shared state")
	}
	var event, replay MaintenanceEvent
	request(clients[0], "requester", "/v1/apply", base, http.StatusOK, &event)
	request(clients[1], "requester", "/v1/apply", base, http.StatusOK, &replay)
	if event.AfterSHA256 != preview.AfterSHA256 || !reflect.DeepEqual(event, replay) {
		t.Fatal("preview or retry differs")
	}
	request(clients[1], "auditor", "/v1/snapshot", "", http.StatusOK, &state)
	if state.Revision != 1 || state.Assets[0].Serviceable {
		t.Fatal("corrective operation was not shared")
	}
	request(clients[0], "requester", "/v1/history", "", http.StatusForbidden, nil)
	var verified LedgerVerification
	request(clients[1], "auditor", "/v1/verify", "", http.StatusOK, &verified)
	if verified.Events != 1 || verified.StateSHA256 != event.AfterSHA256 {
		t.Fatal("HTTP verification mismatch")
	}
}

func TestMaintenanceAdjacentReservationRequiresRealFinishAndCredentialIntegrity(t *testing.T) {
	ledger, dir, tokens := maintenanceFixture(t)
	ctx := t.Context()
	auditor := credential(tokens, "auditor")
	apply := func(role string, command MaintenanceCommand, want error) {
		t.Helper()
		state, err := ledger.Snapshot(ctx, auditor)
		if err != nil {
			t.Fatal(err)
		}
		command.ExpectedWorldRevision = state.Revision
		if i, found := state.ticketIndex(command.TicketID); found {
			command.ExpectedTicketRevision = state.Tickets[i].Revision
		}
		_, err = ledger.Apply(ctx, credential(tokens, role), command)
		if !errors.Is(err, want) {
			t.Fatalf("%s: got %v want %v", command.ID, err, want)
		}
		if want != nil {
			if after, err := ledger.Snapshot(ctx, auditor); err != nil || !reflect.DeepEqual(after, state) {
				t.Fatal("rejected operation mutated state")
			}
		}
	}
	for i, suffix := range []string{"a", "b"} {
		apply("requester", MaintenanceCommand{ID: "cmd-request-" + suffix, Action: MaintenanceRequest, TicketID: "ticket-" + suffix, Kind: MaintenancePreventive, AssetID: "asset-" + suffix, Minutes: 5, Deadline: 1800003600}, nil)
		apply("planner", MaintenanceCommand{ID: "cmd-approve-" + suffix, Action: MaintenanceApprove, TicketID: "ticket-" + suffix}, nil)
		apply("planner", MaintenanceCommand{ID: "cmd-schedule-" + suffix, Action: MaintenanceSchedule, TicketID: "ticket-" + suffix, TechnicianID: "actor-technician", Start: 1800000000 + int64(i)*300}, nil)
	}
	apply("technician", MaintenanceCommand{ID: "cmd-start-a", Action: MaintenanceStart, TicketID: "ticket-a"}, nil)
	apply("scheduler", MaintenanceCommand{ID: "cmd-boundary", Action: MaintenanceAdvance, AdvanceTo: 1800000300}, nil)
	apply("technician", MaintenanceCommand{ID: "cmd-start-b", Action: MaintenanceStart, TicketID: "ticket-b"}, ErrLedgerConflict)
	apply("technician", MaintenanceCommand{ID: "cmd-finish-a", Action: MaintenanceFinish, TicketID: "ticket-a", WorkMinutes: 5}, nil)
	apply("technician", MaintenanceCommand{ID: "cmd-start-b", Action: MaintenanceStart, TicketID: "ticket-b"}, nil)
	if got, err := ledger.Verify(ctx, auditor); err != nil || got.Events != 10 {
		t.Fatalf("boundary history did not verify: %+v %v", got, err)
	}
	if _, err := ledger.db.ExecContext(ctx, "UPDATE ledger_credentials SET token_sha=? WHERE actor_id='actor-backup'", strings.Repeat("z", 64)); err != nil {
		t.Fatal(err)
	}
	if _, err := ledger.Snapshot(ctx, auditor); !errors.Is(err, ErrLedgerIntegrity) {
		t.Fatal("malformed unrelated private credential row did not invalidate authority")
	}
	if err := ledger.Close(); err != nil {
		t.Fatal(err)
	}
	if wrong, err := OpenMaintenance(ctx, dir); err == nil {
		wrong.Close()
		t.Fatal("malformed credential row accepted on reopen")
	} else if !errors.Is(err, ErrLedgerIntegrity) {
		t.Fatal(err)
	}
}
