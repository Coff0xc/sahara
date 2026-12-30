package app

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/world"
)

func TestWorldBookingCLI(t *testing.T) {
	root, err := privatefile.MkdirTemp(t.TempDir(), "booking-cli-")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "state")
	write := func(name string, value any) string {
		t.Helper()
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(root, name)
		if err := privatefile.WriteExclusive(path, raw); err != nil {
			t.Fatal(err)
		}
		return path
	}
	spec := world.BookingSpec{Version: world.BookingVersion, WorldID: "world-cli-lodging", Site: "synthetic-lodging", Clock: 1800000000,
		Rooms: []world.BookingRoomSpec{{ID: "room-test", Class: "standard", Capacity: 2, NightlyRateCents: 1000}}}
	tokens, credentials := map[string]string{}, map[world.LedgerRole]string{}
	for i, role := range []world.LedgerRole{world.BookingGuest, world.BookingReservation, world.BookingFrontdesk, world.BookingHousekeeping, world.LedgerScheduler, world.LedgerAdmin, world.LedgerAuditor} {
		id := "actor-" + string(role)
		actor := world.BookingActorSpec{LedgerActorSpec: world.LedgerActorSpec{ID: id, Role: role}}
		if role == world.BookingGuest {
			actor.CreditCents = 10000
		}
		spec.Actors = append(spec.Actors, actor)
		token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{byte(i + 1)}, 32))
		tokens[id] = token
		credentials[role] = write(id+".json", world.LedgerCredential{Actor: id, Token: token})
	}
	invoke := func(want error, args ...string) []byte {
		t.Helper()
		var out, diag bytes.Buffer
		err := Run(t.Context(), append([]string{"world", "booking"}, args...), &out, &diag)
		if !errors.Is(err, want) {
			t.Fatalf("%v: %v %s", args, err, diag.String())
		}
		if want != nil && out.Len() != 0 {
			t.Fatal("rejected booking command returned output")
		}
		for _, token := range tokens {
			if bytes.Contains(out.Bytes(), []byte(token)) || bytes.Contains(diag.Bytes(), []byte(token)) {
				t.Fatal("credential leaked")
			}
		}
		return out.Bytes()
	}
	specPath, tokensPath := write("spec.json", spec), write("tokens.json", tokens)
	var verification world.LedgerVerification
	if err := json.Unmarshal(invoke(nil, "init", "--state-dir", dir, "--spec", specPath, "--tokens", tokensPath), &verification); err != nil || verification.Events != 0 {
		t.Fatal("booking not initialized at genesis")
	}
	cmd := world.BookingCommand{ID: "cmd-request", Action: world.BookingRequest, BookingID: "booking-test", RoomID: "room-test", Arrival: spec.Clock + 3600, Departure: spec.Clock + 3600 + 86400, Occupants: 1}
	commandPath := write("request.json", cmd)
	invoke(world.ErrLedgerPermission, "apply", "--state-dir", dir, "--credential", credentials[world.BookingReservation], "--command", commandPath)
	var preview world.BookingPreview
	if err := json.Unmarshal(invoke(nil, "preview", "--state-dir", dir, "--credential", credentials[world.BookingGuest], "--command", commandPath), &preview); err != nil || preview.NextState.Revision != 1 || preview.NextState.Bookings[0].TotalCents != 1000 {
		t.Fatal("booking price could not be previewed")
	}
	var state world.BookingState
	if err := json.Unmarshal(invoke(nil, "snapshot", "--state-dir", dir, "--credential", credentials[world.LedgerAuditor]), &state); err != nil || state.Revision != 0 {
		t.Fatal("preview or denied action wrote actual booking")
	}
	var receipt world.BookingEvent
	first := invoke(nil, "apply", "--state-dir", dir, "--credential", credentials[world.BookingGuest], "--command", commandPath)
	if err := json.Unmarshal(first, &receipt); err != nil || receipt.AfterSHA256 != preview.AfterSHA256 {
		t.Fatal("booking preview and actual receipt differ")
	}
	if retry := invoke(nil, "apply", "--state-dir", dir, "--credential", credentials[world.BookingGuest], "--command", commandPath); !bytes.Equal(first, retry) {
		t.Fatal("request retry produced different receipt")
	}
	confirm := write("confirm.json", world.BookingCommand{ID: "cmd-confirm", Action: world.BookingConfirm, BookingID: "booking-test", ExpectedWorldRevision: 1, ExpectedBookingRevision: 1})
	invoke(nil, "apply", "--state-dir", dir, "--credential", credentials[world.BookingReservation], "--command", confirm)
	if err := json.Unmarshal(invoke(nil, "verify", "--state-dir", dir, "--credential", credentials[world.LedgerAuditor]), &verification); err != nil || verification.Events != 2 {
		t.Fatal("booking independent history failed")
	}
}
