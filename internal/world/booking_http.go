package world

import (
	"encoding/json"
	"errors"

	"github.com/Coff0xc/sahara/internal/canonical"
)

func DecodeBookingSpec(raw []byte) (BookingSpec, error) {
	var spec BookingSpec
	if len(raw) == 0 || len(raw) > 64<<10 || canonical.ValidateUniqueJSONKeys(raw) != nil || json.Unmarshal(raw, &spec) != nil {
		return BookingSpec{}, ErrLedgerRule
	}
	fields, err := exactLedgerObject(raw, []string{"version", "world_id", "site", "clock_unix_seconds", "rooms", "actors"})
	if err != nil {
		return BookingSpec{}, err
	}
	var rooms, actors []json.RawMessage
	if json.Unmarshal(fields["rooms"], &rooms) != nil || json.Unmarshal(fields["actors"], &actors) != nil || len(rooms) != len(spec.Rooms) || len(actors) != len(spec.Actors) {
		return BookingSpec{}, ErrLedgerRule
	}
	for _, room := range rooms {
		if _, err := exactLedgerObject(room, []string{"id", "class", "capacity", "nightly_rate_cents"}); err != nil {
			return BookingSpec{}, err
		}
	}
	for i, actor := range actors {
		required := []string{"id", "role"}
		if spec.Actors[i].Role == BookingGuest {
			required = append(required, "credit_cents")
		}
		if _, err := exactLedgerObject(actor, required); err != nil {
			return BookingSpec{}, err
		}
	}
	return spec, nil
}

func DecodeBookingCommand(raw []byte) (BookingCommand, error) {
	var cmd BookingCommand
	fields, err := decodeLedgerFields(raw, []string{"id", "action", "expected_world_revision", "booking_id", "expected_booking_revision", "room_id", "expected_room_revision", "arrival_unix_seconds", "departure_unix_seconds", "occupants", "advance_to_unix_seconds", "target_actor"})
	if err != nil || json.Unmarshal(raw, &cmd) != nil || cmd.validate() != nil {
		return BookingCommand{}, ErrLedgerRule
	}
	required := []string{"id", "action", "expected_world_revision"}
	switch cmd.Action {
	case BookingRequest:
		required = append(required, "booking_id", "room_id", "arrival_unix_seconds", "departure_unix_seconds", "occupants")
	case BookingCleanRoom:
		required = append(required, "room_id", "expected_room_revision")
	case BookingAdvance:
		required = append(required, "advance_to_unix_seconds")
	case BookingRevoke:
		required = append(required, "target_actor")
	default:
		required = append(required, "booking_id", "expected_booking_revision")
	}
	if !exactLedgerFields(fields, required) {
		return BookingCommand{}, ErrLedgerRule
	}
	return cmd, nil
}

func ListenBookingHTTP(ledger *BookingLedger, bind string) (*LedgerHTTPServer, error) {
	if ledger == nil {
		return nil, errors.New("booking HTTP requires a local ledger")
	}
	return listenDomainLedgerHTTP[BookingCommand, BookingPreview, BookingState, BookingEvent](ledger, bind, DecodeBookingCommand)
}
