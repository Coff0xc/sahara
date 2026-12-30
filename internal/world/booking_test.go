package world

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

func bookingFixture(t *testing.T) (*BookingLedger, BookingSpec, string, map[string]string) {
	t.Helper()
	spec := BookingSpec{Version: BookingVersion, WorldID: "world-lodging", Site: "synthetic-lodging", Clock: 1800000000,
		Rooms: []BookingRoomSpec{{ID: "room-a", Class: "standard", Capacity: 2, NightlyRateCents: 10000}, {ID: "room-b", Class: "suite", Capacity: 4, NightlyRateCents: 20000}}}
	tokens := map[string]string{}
	for i, role := range bookingRoles() {
		id := "actor-" + string(role)
		actor := BookingActorSpec{LedgerActorSpec: LedgerActorSpec{ID: id, Role: role}}
		if role == BookingGuest {
			actor.CreditCents = 200000
		}
		spec.Actors = append(spec.Actors, actor)
		tokens[id] = base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{byte(i + 1)}, 32))
	}
	for i, guest := range []struct {
		id     string
		credit int64
	}{{"actor-second", 100000}, {"actor-low", 5000}} {
		spec.Actors = append(spec.Actors, BookingActorSpec{LedgerActorSpec: LedgerActorSpec{ID: guest.id, Role: BookingGuest}, CreditCents: guest.credit})
		tokens[guest.id] = base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{byte(i + 30)}, 32))
	}
	dir, err := privatefile.MkdirTemp(t.TempDir(), "lodging-")
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := CreateBooking(t.Context(), dir, spec, tokens)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ledger.Close() })
	return ledger, spec, dir, tokens
}

func TestBookingDurableCalendarOccupancyChargingAndRecovery(t *testing.T) {
	ledger, spec, dir, tokens := bookingFixture(t)
	ctx := t.Context()
	auditor := credential(tokens, "auditor")
	snapshot := func() BookingState {
		t.Helper()
		s, err := ledger.Snapshot(ctx, auditor)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	issue := func(role string, cmd BookingCommand, want error) BookingEvent {
		t.Helper()
		before := snapshot()
		cmd.ExpectedWorldRevision = before.Revision
		if i, found := before.bookingIndex(cmd.BookingID); found {
			cmd.ExpectedBookingRevision = before.Bookings[i].Revision
		}
		if i := before.roomIndex(cmd.RoomID); i >= 0 && cmd.Action == BookingCleanRoom {
			cmd.ExpectedRoomRevision = before.Rooms[i].Revision
		}
		event, err := ledger.Apply(ctx, credential(tokens, role), cmd)
		if !errors.Is(err, want) {
			t.Fatalf("%s: got %v want %v", cmd.ID, err, want)
		}
		after := snapshot()
		if want == nil {
			if event.Sequence != before.Revision+1 || event.BeforeSHA256 != ledgerDigest(before) || event.AfterSHA256 != ledgerDigest(after) {
				t.Fatal("event did not bind actual states")
			}
		} else if !reflect.DeepEqual(before, after) {
			t.Fatal("rejected booking command changed state")
		}
		return event
	}
	request := func(role, suffix, room string, arrival, nights, occupants int64, want error) BookingEvent {
		return issue(role, BookingCommand{ID: "cmd-request-" + suffix, Action: BookingRequest, BookingID: "booking-" + suffix, RoomID: room,
			Arrival: arrival, Departure: arrival + nights*bookingNightSeconds, Occupants: occupants}, want)
	}
	step := func(role, suffix, booking string, action BookingAction, want error) {
		issue(role, BookingCommand{ID: "cmd-" + suffix, Action: action, BookingID: "booking-" + booking}, want)
	}
	advance := func(suffix string, clock int64) {
		issue("scheduler", BookingCommand{ID: "cmd-" + suffix, Action: BookingAdvance, AdvanceTo: clock}, nil)
	}
	clean := func(suffix, role string, want error) {
		issue(role, BookingCommand{ID: "cmd-" + suffix, Action: BookingCleanRoom, RoomID: "room-a"}, want)
	}
	guest := func() BookingActor { s := snapshot(); return s.Actors[s.actorIndex("actor-guest")] }
	booking := func(suffix string) BookingRecord {
		s := snapshot()
		i, found := s.bookingIndex("booking-" + suffix)
		if !found {
			t.Fatal("missing booking")
		}
		return s.Bookings[i]
	}
	now := spec.Clock
	start := now + 3*bookingNightSeconds
	end := start + 2*bookingNightSeconds
	first := request("guest", "stay", "room-a", start, 2, 2, nil)
	step("guest", "denied-self-confirm", "stay", BookingConfirm, ErrLedgerPermission)
	step("reservation", "confirm-stay", "stay", BookingConfirm, nil)
	if g := guest(); g.HeldCents != 20000 || g.SpentCents != 0 {
		t.Fatal("confirmation did not reserve exact price")
	}
	if e, err := ledger.Apply(ctx, credential(tokens, "guest"), first.Command); err != nil || !reflect.DeepEqual(e, first) || snapshot().Revision != 2 {
		t.Fatal("idempotent request retry changed state", err)
	}
	request("guest", "overcapacity", "room-a", start, 1, 3, ErrLedgerRule)
	request("second", "overlap", "room-a", start+bookingNightSeconds, 1, 1, nil)
	step("reservation", "overlap-confirm", "overlap", BookingConfirm, ErrLedgerConflict)
	step("guest", "foreign-cancel", "overlap", BookingCancel, ErrLedgerPermission)
	step("second", "cancel-overlap", "overlap", BookingCancel, nil)
	request("low", "credit", "room-b", start, 1, 1, nil)
	step("reservation", "insufficient-credit", "credit", BookingConfirm, ErrLedgerRule)
	step("reservation", "decline-credit", "credit", BookingDecline, nil)
	request("guest", "early", "room-b", now+2*bookingNightSeconds, 1, 1, nil)
	step("reservation", "confirm-early", "early", BookingConfirm, nil)
	step("guest", "cancel-early", "early", BookingCancel, nil)
	if booking("early").ChargedCents != 0 || guest().HeldCents != 20000 {
		t.Fatal("early cancellation did not release hold")
	}
	request("guest", "late", "room-b", now+bookingNightSeconds, 2, 1, nil)
	step("reservation", "confirm-late", "late", BookingConfirm, nil)
	advance("late-window", now+1)
	step("guest", "cancel-late", "late", BookingCancel, nil)
	if booking("late").ChargedCents != 20000 || guest().HeldCents != 20000 || guest().SpentCents != 20000 {
		t.Fatal("late cancellation incorrectly released or charged credit")
	}
	request("second", "next", "room-a", end, 1, 1, nil)
	step("reservation", "confirm-next", "next", BookingConfirm, nil)
	step("frontdesk", "early-check-in", "stay", BookingCheckIn, ErrLedgerRule)
	advance("arrival", start)
	step("frontdesk", "check-in-stay", "stay", BookingCheckIn, nil)
	if s := snapshot(); s.Rooms[0].Condition != BookingRoomOccupied || s.Rooms[0].OccupiedBookingID != "booking-stay" {
		t.Fatal("check-in did not claim the actual room")
	}
	issue("housekeeping", BookingCommand{ID: "cmd-clean-occupied", Action: BookingCleanRoom, RoomID: "room-a"}, ErrLedgerRule)
	advance("late-checkout", end+1)
	step("frontdesk", "check-in-next-before-release", "next", BookingCheckIn, ErrLedgerRule)
	step("frontdesk", "check-out-stay", "stay", BookingCheckOut, nil)
	if g := guest(); g.HeldCents != 0 || g.SpentCents != 40000 || snapshot().Rooms[0].Condition != BookingRoomDirty {
		t.Fatal("checkout did not settle booked price and dirty room")
	}
	step("frontdesk", "check-in-next-dirty", "next", BookingCheckIn, ErrLedgerRule)
	clean("wrong-clean-role", "frontdesk", ErrLedgerPermission)
	clean("clean-first", "housekeeping", nil)
	step("frontdesk", "check-in-next", "next", BookingCheckIn, nil)
	advance("checkout-next-time", end+bookingNightSeconds)
	step("frontdesk", "check-out-next", "next", BookingCheckOut, nil)
	clean("clean-second", "housekeeping", nil)
	if s := snapshot(); s.Rooms[0].Revision != 6 || s.Rooms[0].Condition != BookingRoomClean || len(s.Rooms[0].Cleanings) != 2 {
		t.Fatal("room turnover history did not reconcile")
	}
	noShow := snapshot().Clock + bookingNightSeconds
	request("guest", "no-show", "room-b", noShow, 2, 1, nil)
	step("reservation", "confirm-no-show", "no-show", BookingConfirm, nil)
	request("second", "expire", "room-a", noShow, 1, 1, nil)
	advance("no-show-clock", noShow+bookingGraceSeconds)
	if b := booking("no-show"); b.Status != BookingNoShow || b.ChargedCents != 20000 {
		t.Fatal("no-show did not charge one night")
	}
	if b := booking("expire"); b.Status != BookingExpired || b.ChargedCents != 0 {
		t.Fatal("pending request expiry was incorrect")
	}
	if g := guest(); g.HeldCents != 0 || g.SpentCents != 60000 {
		t.Fatal("settled simulated credit differs after expiry")
	}
	final := snapshot()
	verified, err := ledger.Verify(ctx, auditor)
	if err != nil || verified.Events != final.Revision || verified.StateSHA256 != ledgerDigest(final) {
		t.Fatalf("history replay failed: %+v %v", verified, err)
	}
	wrong := final
	wrong.Actors = append([]BookingActor(nil), final.Actors...)
	wrong.Actors[wrong.actorIndex("actor-guest")].SpentCents++
	normal, _, _ := initializeBooking(spec)
	if err := validateBookingState(normal, wrong); !errors.Is(err, ErrLedgerIntegrity) {
		t.Fatal("independent accounting accepted drift")
	}
	if err := ledger.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenBooking(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if got, err := reopened.Snapshot(ctx, auditor); err != nil || !reflect.DeepEqual(got, final) {
		t.Fatalf("restarted booking state differs: %v", err)
	}
	if got, err := reopened.Verify(ctx, auditor); err != nil || got != verified {
		t.Fatalf("restarted verification differs: %v", err)
	}
	// Alter an early receipt without changing its SQL command index or the
	// materialized room/credit state; only full event-chain replay can prove
	// the historical authority is no longer intact.
	var raw []byte
	if err := reopened.db.QueryRowContext(ctx, "SELECT event FROM ledger_events WHERE seq=2").Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var altered BookingEvent
	if err := json.Unmarshal(raw, &altered); err != nil {
		t.Fatal(err)
	}
	altered.ObservedAt++
	altered.SHA256 = altered.digest()
	if _, err := reopened.db.ExecContext(ctx, "UPDATE ledger_events SET event=? WHERE seq=2", ledgerJSON(altered)); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.Verify(ctx, auditor); !errors.Is(err, ErrLedgerIntegrity) {
		t.Fatal("rehashed early lodging receipt bypassed independent replay", err)
	}
}

func TestBookingConcurrentRoomReservationAndReplay(t *testing.T) {
	ledger, spec, dir, tokens := bookingFixture(t)
	ctx := t.Context()
	for i, guest := range []string{"guest", "second"} {
		suffix := []string{"a", "b"}[i]
		_, err := ledger.Apply(ctx, credential(tokens, guest), BookingCommand{ID: "cmd-request-" + suffix, Action: BookingRequest, ExpectedWorldRevision: int64(i), BookingID: "booking-" + suffix,
			RoomID: "room-a", Arrival: spec.Clock + 3600, Departure: spec.Clock + 3600 + bookingNightSeconds, Occupants: 1})
		if err != nil {
			t.Fatal(err)
		}
	}
	other, err := OpenBooking(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	var wg sync.WaitGroup
	type result struct {
		event BookingEvent
		cmd   BookingCommand
		err   error
	}
	results := make(chan result, 2)
	for i, client := range []*BookingLedger{ledger, other} {
		wg.Add(1)
		go func(i int, client *BookingLedger) {
			defer wg.Done()
			suffix := []string{"a", "b"}[i]
			cmd := BookingCommand{ID: "cmd-confirm-" + suffix, Action: BookingConfirm, ExpectedWorldRevision: 2, BookingID: "booking-" + suffix, ExpectedBookingRevision: 1}
			e, err := client.Apply(ctx, credential(tokens, "reservation"), cmd)
			results <- result{e, cmd, err}
		}(i, client)
	}
	wg.Wait()
	close(results)
	var accepted, denied result
	for got := range results {
		if got.err == nil {
			accepted = got
		} else if errors.Is(got.err, ErrLedgerConflict) {
			denied = got
		} else {
			t.Fatal(got.err)
		}
	}
	if accepted.event.Sequence != 3 || denied.cmd.ID == "" {
		t.Fatal("expected one room reservation winner")
	}
	denied.cmd.ExpectedWorldRevision = 3
	if _, err := other.Apply(ctx, credential(tokens, "reservation"), denied.cmd); !errors.Is(err, ErrLedgerConflict) {
		t.Fatal("revised competing booking acquired an occupied date range", err)
	}
	if e, err := other.Apply(ctx, credential(tokens, "reservation"), accepted.cmd); err != nil || !reflect.DeepEqual(e, accepted.event) {
		t.Fatal("exact replay changed booking hold", err)
	}
	state, err := ledger.Snapshot(ctx, credential(tokens, "auditor"))
	if err != nil || state.Revision != 3 || state.Actors[state.actorIndex("actor-guest")].HeldCents+state.Actors[state.actorIndex("actor-second")].HeldCents != 10000 {
		t.Fatal("competing confirmation double-held credit")
	}
	if verified, err := ledger.Verify(ctx, credential(tokens, "auditor")); err != nil || verified.Events != 3 {
		t.Fatal("concurrent calendar history failed to verify", err)
	}
}

func TestBookingRealHTTPPreviewAndBoundaries(t *testing.T) {
	ledger, spec, _, tokens := bookingFixture(t)
	server, err := ListenBookingHTTP(ledger, "127.0.0.1:0")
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
	request := func(client *http.Client, role, path string, body []byte, want int, out any) {
		t.Helper()
		method := http.MethodGet
		if body != nil {
			method = http.MethodPost
		}
		r, err := http.NewRequestWithContext(ctx, method, "http://"+server.Address()+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if role != "" {
			r.Header.Set("X-World-Actor", "actor-"+role)
			r.Header.Set("Authorization", "Bearer "+tokens["actor-"+role])
		}
		if body != nil {
			r.Header.Set("Content-Type", "application/json")
		}
		resp, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != want {
			t.Fatalf("%s: expected %d got %d: %s", path, want, resp.StatusCode, raw)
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
	cmd := BookingCommand{ID: "cmd-http", Action: BookingRequest, BookingID: "booking-http", RoomID: "room-a", Arrival: spec.Clock + 3600, Departure: spec.Clock + 3600 + bookingNightSeconds, Occupants: 1}
	base := ledgerJSON(cmd)
	for _, bad := range [][]byte{append(bytes.Clone(base[:len(base)-1]), []byte(`,"expected_booking_revision":0}`)...), bytes.Replace(base, []byte(`"occupants"`), []byte(`"Occupants"`), 1), bytes.Replace(base, []byte(`"expected_world_revision":0,`), nil, 1)} {
		request(clients[0], "guest", "/v1/apply", bad, http.StatusBadRequest, nil)
	}
	request(clients[1], "", "/v1/snapshot", nil, http.StatusUnauthorized, nil)
	request(clients[0], "reservation", "/v1/apply", base, http.StatusForbidden, nil)
	var preview BookingPreview
	request(clients[0], "guest", "/v1/preview", base, http.StatusOK, &preview)
	var state BookingState
	request(clients[1], "auditor", "/v1/snapshot", nil, http.StatusOK, &state)
	if state.Revision != 0 || len(state.Bookings) != 0 || preview.NextState.Revision != 1 {
		t.Fatal("preview wrote actual room state")
	}
	var event, retry BookingEvent
	request(clients[0], "guest", "/v1/apply", base, http.StatusOK, &event)
	request(clients[1], "guest", "/v1/apply", base, http.StatusOK, &retry)
	if event.AfterSHA256 != preview.AfterSHA256 || !reflect.DeepEqual(event, retry) {
		t.Fatal("HTTP preview/apply/retry mismatch")
	}
	var verified LedgerVerification
	request(clients[1], "auditor", "/v1/verify", nil, http.StatusOK, &verified)
	if verified.Events != 1 || verified.HeadSHA256 != event.SHA256 {
		t.Fatal("HTTP history mismatch")
	}
}

func TestBookingGuestViewsAndPreviewHideForeignBusinessRecords(t *testing.T) {
	ledger, spec, _, tokens := bookingFixture(t)
	ctx := t.Context()
	auditor := credential(tokens, "auditor")
	apply := func(role string, cmd BookingCommand) {
		t.Helper()
		state, err := ledger.Snapshot(ctx, auditor)
		if err != nil {
			t.Fatal(err)
		}
		cmd.ExpectedWorldRevision = state.Revision
		if i, found := state.bookingIndex(cmd.BookingID); found {
			cmd.ExpectedBookingRevision = state.Bookings[i].Revision
		}
		if i := state.roomIndex(cmd.RoomID); i >= 0 && cmd.Action == BookingCleanRoom {
			cmd.ExpectedRoomRevision = state.Rooms[i].Revision
		}
		if _, err := ledger.Apply(ctx, credential(tokens, role), cmd); err != nil {
			t.Fatalf("%s: %v", cmd.ID, err)
		}
	}
	arrival := spec.Clock + 3600
	apply("guest", BookingCommand{ID: "cmd-owner-request", Action: BookingRequest, BookingID: "booking-owner-secret", RoomID: "room-a", Arrival: arrival, Departure: arrival + bookingNightSeconds, Occupants: 1})
	apply("reservation", BookingCommand{ID: "cmd-owner-confirm", Action: BookingConfirm, BookingID: "booking-owner-secret"})
	apply("scheduler", BookingCommand{ID: "cmd-owner-arrival", Action: BookingAdvance, AdvanceTo: arrival})
	apply("frontdesk", BookingCommand{ID: "cmd-owner-checkin", Action: BookingCheckIn, BookingID: "booking-owner-secret"})
	server, err := ListenBookingHTTP(ledger, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	serviceCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- server.Serve(serviceCtx) }()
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
	call := func(client *http.Client, role, path string, command *BookingCommand, want int, out any) []byte {
		t.Helper()
		method, body := http.MethodGet, []byte(nil)
		if command != nil {
			method, body = http.MethodPost, ledgerJSON(*command)
		}
		r, err := http.NewRequestWithContext(serviceCtx, method, "http://"+server.Address()+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("X-World-Actor", "actor-"+role)
		r.Header.Set("Authorization", "Bearer "+tokens["actor-"+role])
		if command != nil {
			r.Header.Set("Content-Type", "application/json")
		}
		resp, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != want {
			t.Fatalf("HTTP %s expected %d, got %d %s", path, want, resp.StatusCode, raw)
		}
		if out != nil {
			if json.Unmarshal(raw, out) != nil {
				t.Fatal("invalid response")
			}
		}
		return raw
	}
	var owner, second, full BookingState
	call(clients[0], "guest", "/v1/snapshot", nil, http.StatusOK, &owner)
	otherRaw := call(clients[1], "second", "/v1/snapshot", nil, http.StatusOK, &second)
	call(clients[1], "auditor", "/v1/snapshot", nil, http.StatusOK, &full)
	if len(owner.Actors) != 1 || len(owner.Bookings) != 1 || owner.Rooms[0].OccupiedBookingID != "booking-owner-secret" || len(second.Actors) != 1 || second.Actors[0].ID != "actor-second" || len(second.Bookings) != 0 ||
		second.Rooms[0].Condition != BookingRoomOccupied || second.Rooms[0].OccupiedBookingID != "" || bytes.Contains(otherRaw, []byte("booking-owner-secret")) || bytes.Contains(otherRaw, []byte(`"actor-guest"`)) || len(full.Bookings) != 1 || len(full.Actors) < 2 {
		t.Fatal("role-scoped views misrepresented room or leaked foreign records")
	}
	cmd := BookingCommand{ID: "cmd-private-preview", Action: BookingRequest, ExpectedWorldRevision: full.Revision, BookingID: "booking-second", RoomID: "room-b", Arrival: arrival + bookingNightSeconds, Departure: arrival + 2*bookingNightSeconds, Occupants: 1}
	var preview BookingPreview
	previewRaw := call(clients[1], "second", "/v1/preview", &cmd, http.StatusOK, &preview)
	authoritative, err := ledger.preview(ctx, credential(tokens, "second"), cmd)
	if err != nil || preview.AfterSHA256 != authoritative.AfterSHA256 || preview.BeforeSHA256 != ledgerDigest(full) || len(preview.NextState.Actors) != 1 || len(preview.NextState.Bookings) != 1 ||
		preview.NextState.Bookings[0].GuestID != "actor-second" || preview.NextState.Rooms[0].OccupiedBookingID != "" || bytes.Contains(previewRaw, []byte("booking-owner-secret")) {
		t.Fatal("guest preview did not retain authority digest with role projection", err)
	}
	for i, id := range []string{"booking-owner-secret", "booking-not-existing"} {
		cancelCmd := BookingCommand{ID: []string{"cmd-foreign-cancel", "cmd-missing-cancel"}[i], Action: BookingCancel, ExpectedWorldRevision: full.Revision, BookingID: id, ExpectedBookingRevision: 3}
		call(clients[1], "second", "/v1/preview", &cancelCmd, http.StatusForbidden, nil)
		call(clients[1], "second", "/v1/apply", &cancelCmd, http.StatusForbidden, nil)
	}
	call(clients[1], "second", "/v1/history", nil, http.StatusForbidden, nil)
	var after BookingState
	call(clients[1], "auditor", "/v1/snapshot", nil, http.StatusOK, &after)
	if !reflect.DeepEqual(full, after) {
		t.Fatal("privacy/preview checks changed authority")
	}
	apply("scheduler", BookingCommand{ID: "cmd-owner-departure", Action: BookingAdvance, AdvanceTo: arrival + bookingNightSeconds})
	apply("frontdesk", BookingCommand{ID: "cmd-owner-checkout", Action: BookingCheckOut, BookingID: "booking-owner-secret"})
	apply("housekeeping", BookingCommand{ID: "cmd-owner-clean", Action: BookingCleanRoom, RoomID: "room-a"})
	// Use fresh response values: absent omitempty occupancy fields must not
	// retain a value from an earlier response during JSON decoding.
	second, full = BookingState{}, BookingState{}
	otherRaw = call(clients[1], "second", "/v1/snapshot", nil, http.StatusOK, &second)
	call(clients[1], "auditor", "/v1/snapshot", nil, http.StatusOK, &full)
	if len(second.Rooms[0].Cleanings) != 0 || second.Rooms[0].Cleanings == nil || bytes.Contains(otherRaw, []byte("actor-housekeeping")) || len(full.Rooms[0].Cleanings) != 1 {
		t.Fatal("guest view exposed cleaning personnel or affected actual audit data")
	}
	if got, err := ledger.Verify(ctx, auditor); err != nil || got.Events != full.Revision || got.StateSHA256 != ledgerDigest(full) {
		t.Fatal("role projection changed history authority", err)
	}
}
