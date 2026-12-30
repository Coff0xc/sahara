package world

import (
	"cmp"
	"fmt"
	"slices"
)

// Derive live guest holds/charges and independently reconstruct the
// reservation calendar and actual room occupancy from recorded timestamps.
func validateBookingState(spec BookingSpec, state BookingState) error {
	normal, genesis, err := initializeBooking(spec)
	if err != nil || ledgerDigest(normal) != ledgerDigest(spec) || state.Version != spec.Version || state.WorldID != spec.WorldID || state.Site != spec.Site ||
		state.Clock < spec.Clock || state.Clock > maxLedgerClock || state.Revision < 0 || state.Revision > MaxLedgerEvents ||
		len(state.Rooms) != len(genesis.Rooms) || len(state.Actors) != len(genesis.Actors) || len(state.Bookings) > maxBookings || state.Bookings == nil {
		return bookingIntegrity("state does not match genesis")
	}
	for i, actor := range state.Actors {
		if actor.BookingActorSpec != genesis.Actors[i].BookingActorSpec {
			return bookingIntegrity("lodging identity changed")
		}
	}
	for i, room := range state.Rooms {
		if room.BookingRoomSpec != genesis.Rooms[i].BookingRoomSpec || room.Cleanings == nil || len(room.Cleanings) > maxBookings {
			return bookingIntegrity("room identity or cleaning capacity changed")
		}
	}
	held, spent := make([]int64, len(state.Actors)), make([]int64, len(state.Actors))
	roomEvents := make([][]bookingRoomEvent, len(state.Rooms))
	calendar := []bookingCalendarEvent{}
	created := map[int64]bool{}
	for i, b := range state.Bookings {
		if !ledgerID(b.ID, "booking") || i > 0 && state.Bookings[i-1].ID >= b.ID || b.CreatedAt < spec.Clock || b.CreatedAt > state.Clock ||
			b.CreatedRevision < 1 || b.CreatedRevision > state.Revision || created[b.CreatedRevision] || b.Revision < 1 || b.Revision > state.Revision-b.CreatedRevision+1 ||
			b.Arrival <= b.CreatedAt || b.Arrival > b.CreatedAt+maxLedgerDue || b.Arrival > maxLedgerClock || b.Departure > maxLedgerClock ||
			b.Departure-b.Arrival < bookingNightSeconds || b.Departure-b.Arrival > 30*bookingNightSeconds || (b.Departure-b.Arrival)%bookingNightSeconds != 0 {
			return bookingIntegrity("invalid booking identity, schedule or revision")
		}
		created[b.CreatedRevision] = true
		guest, room := state.actorIndex(b.GuestID), state.roomIndex(b.RoomID)
		if guest < 0 || room < 0 || state.Actors[guest].Role != BookingGuest || b.Occupants < 1 || b.Occupants > state.Rooms[room].Capacity ||
			b.NightlyRateCents != state.Rooms[room].NightlyRateCents || b.TotalCents != b.NightlyRateCents*((b.Departure-b.Arrival)/bookingNightSeconds) {
			return bookingIntegrity("booking guest, room capacity or price does not reconcile")
		}
		if err := validateBookingHistory(state, b); err != nil {
			return err
		}
		if reservedBooking(b.Status) {
			held[guest] += b.TotalCents
		}
		spent[guest] += b.ChargedCents
		if b.ConfirmedRevision > 0 {
			calendar = append(calendar, bookingCalendarEvent{revision: b.ConfirmedRevision, booking: b})
			if b.ClosedRevision > 0 {
				calendar = append(calendar, bookingCalendarEvent{revision: b.ClosedRevision, booking: b, release: true})
			}
		}
		if b.CheckedInRevision > 0 {
			roomEvents[room] = append(roomEvents[room], bookingRoomEvent{b.CheckedInRevision, b.CheckedInAt, BookingRoomOccupied, b.ID})
		}
		if b.CheckedOutRevision > 0 {
			roomEvents[room] = append(roomEvents[room], bookingRoomEvent{b.CheckedOutRevision, b.CheckedOutAt, BookingRoomDirty, b.ID})
		}
	}
	for i, actor := range state.Actors {
		if actor.HeldCents != held[i] || actor.SpentCents != spent[i] || held[i]+spent[i] > actor.CreditCents {
			return bookingIntegrity("synthetic guest credit does not reconcile")
		}
	}
	if err := reconcileBookingCalendar(calendar); err != nil {
		return err
	}
	return reconcileBookingRooms(genesis, state, roomEvents)
}

func bookingIntegrity(message string) error { return fmt.Errorf("%w: %s", ErrLedgerIntegrity, message) }

func validateBookingHistory(state BookingState, b BookingRecord) error {
	if b.ConfirmedRevision == 0 {
		if b.ConfirmedAt != 0 {
			return bookingIntegrity("confirmation timestamp without revision")
		}
	} else if b.ConfirmedRevision <= b.CreatedRevision || b.ConfirmedRevision > state.Revision || b.ConfirmedAt < b.CreatedAt || b.ConfirmedAt >= b.Arrival || b.ConfirmedAt > state.Clock {
		return bookingIntegrity("invalid confirmation timeline")
	}
	if b.CheckedInRevision == 0 {
		if b.CheckedInAt != 0 {
			return bookingIntegrity("check-in timestamp without revision")
		}
	} else if b.ConfirmedRevision == 0 || b.CheckedInRevision <= b.ConfirmedRevision || b.CheckedInRevision > state.Revision || b.CheckedInAt < b.Arrival || b.CheckedInAt >= b.Arrival+bookingGraceSeconds || b.CheckedInAt > state.Clock {
		return bookingIntegrity("invalid actual check-in timeline")
	}
	if b.CheckedOutRevision == 0 {
		if b.CheckedOutAt != 0 {
			return bookingIntegrity("checkout timestamp without revision")
		}
	} else if b.CheckedInRevision == 0 || b.CheckedOutRevision <= b.CheckedInRevision || b.CheckedOutRevision > state.Revision || b.CheckedOutAt <= b.CheckedInAt || b.CheckedOutAt > state.Clock {
		return bookingIntegrity("invalid actual checkout timeline")
	}
	if terminalBooking(b.Status) {
		if b.ClosedRevision <= b.CreatedRevision || b.ClosedRevision > state.Revision || b.ClosedAt < b.CreatedAt || b.ClosedAt > state.Clock ||
			b.ConfirmedRevision > 0 && (b.ClosedRevision <= b.ConfirmedRevision || b.ClosedAt < b.ConfirmedAt) {
			return bookingIntegrity("invalid booking closure timeline")
		}
	} else if b.ClosedRevision != 0 || b.ClosedAt != 0 || b.ChargedCents != 0 {
		return bookingIntegrity("open booking has terminal accounting")
	}
	confirmed, checkedIn, checkedOut := b.ConfirmedRevision > 0, b.CheckedInRevision > 0, b.CheckedOutRevision > 0
	var revision, charge int64
	switch b.Status {
	case BookingRequested:
		if confirmed || checkedIn || checkedOut || state.Clock >= b.Arrival {
			return bookingIntegrity("invalid pending request")
		}
		revision = 1
	case BookingConfirmed:
		if !confirmed || checkedIn || checkedOut || state.Clock >= b.Arrival+bookingGraceSeconds {
			return bookingIntegrity("invalid confirmed reservation")
		}
		revision = 2
	case BookingCheckedIn:
		if !confirmed || !checkedIn || checkedOut {
			return bookingIntegrity("invalid occupied booking")
		}
		revision = 3
	case BookingCompleted:
		if !confirmed || !checkedIn || !checkedOut || b.ClosedRevision != b.CheckedOutRevision || b.ClosedAt != b.CheckedOutAt {
			return bookingIntegrity("invalid completed lodging")
		}
		revision, charge = 4, b.TotalCents
	case BookingCancelled:
		if checkedIn || checkedOut || b.ClosedAt >= b.Arrival+bookingGraceSeconds || !confirmed && b.ClosedAt >= b.Arrival {
			return bookingIntegrity("invalid cancellation")
		}
		revision = 2
		if confirmed {
			revision, charge = 3, bookingCancellationCharge(b, b.ClosedAt)
		}
	case BookingDeclined:
		if confirmed || checkedIn || checkedOut || b.ClosedAt >= b.Arrival {
			return bookingIntegrity("invalid declined request")
		}
		revision = 2
	case BookingExpired:
		if confirmed || checkedIn || checkedOut || b.ClosedAt < b.Arrival {
			return bookingIntegrity("invalid expired request")
		}
		revision = 2
	case BookingNoShow:
		if !confirmed || checkedIn || checkedOut || b.ClosedAt < b.Arrival+bookingGraceSeconds {
			return bookingIntegrity("invalid no-show closure")
		}
		revision, charge = 3, b.NightlyRateCents
	default:
		return bookingIntegrity("invalid booking status")
	}
	if b.Revision != revision || b.ChargedCents != charge {
		return bookingIntegrity("booking status, revision and amount charged disagree")
	}
	return nil
}

type bookingCalendarEvent struct {
	revision int64
	booking  BookingRecord
	release  bool
}

func reconcileBookingCalendar(events []bookingCalendarEvent) error {
	slices.SortFunc(events, func(a, b bookingCalendarEvent) int {
		if n := cmp.Compare(a.revision, b.revision); n != 0 {
			return n
		}
		if a.release != b.release {
			if a.release {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.booking.ID, b.booking.ID)
	})
	active := map[string]map[string]BookingRecord{}
	var previousConfirm int64
	for _, event := range events {
		b := event.booking
		if event.release {
			if _, found := active[b.RoomID][b.ID]; !found {
				return bookingIntegrity("calendar release without prior hold")
			}
			delete(active[b.RoomID], b.ID)
			continue
		}
		if event.revision == previousConfirm {
			return bookingIntegrity("duplicate reservation confirmation revision")
		}
		previousConfirm = event.revision
		for _, existing := range active[b.RoomID] {
			if b.Arrival < existing.Departure && existing.Arrival < b.Departure {
				return bookingIntegrity("overlapping confirmed room reservations")
			}
		}
		if active[b.RoomID] == nil {
			active[b.RoomID] = map[string]BookingRecord{}
		}
		active[b.RoomID][b.ID] = b
	}
	return nil
}

type bookingRoomEvent struct {
	revision, at int64
	condition    BookingRoomCondition
	bookingID    string
}

func reconcileBookingRooms(genesis, state BookingState, events [][]bookingRoomEvent) error {
	usedRevisions := map[int64]bool{}
	for i, room := range state.Rooms {
		var previous int64
		for _, cleaning := range room.Cleanings {
			actor := state.actorIndex(cleaning.ActorID)
			if actor < 0 || state.Actors[actor].Role != BookingHousekeeping || cleaning.At < genesis.Clock || cleaning.At > state.Clock || cleaning.WorldRevision <= previous || cleaning.WorldRevision > state.Revision {
				return bookingIntegrity("invalid recorded room cleaning")
			}
			previous = cleaning.WorldRevision
			events[i] = append(events[i], bookingRoomEvent{cleaning.WorldRevision, cleaning.At, BookingRoomClean, ""})
		}
		slices.SortFunc(events[i], func(a, b bookingRoomEvent) int { return cmp.Compare(a.revision, b.revision) })
		condition, occupied, clock := BookingRoomClean, "", genesis.Clock
		for _, event := range events[i] {
			if usedRevisions[event.revision] || event.at < clock {
				return bookingIntegrity("room mutation timeline conflicts")
			}
			usedRevisions[event.revision] = true
			clock = event.at
			switch event.condition {
			case BookingRoomOccupied:
				if condition != BookingRoomClean || occupied != "" {
					return bookingIntegrity("room occupied without cleaning or release")
				}
				occupied = event.bookingID
			case BookingRoomDirty:
				if condition != BookingRoomOccupied || occupied != event.bookingID {
					return bookingIntegrity("room checkout did not match current occupant")
				}
				occupied = ""
			case BookingRoomClean:
				if condition != BookingRoomDirty || occupied != "" {
					return bookingIntegrity("cleaning without released dirty room")
				}
			}
			condition = event.condition
		}
		if room.Condition != condition || room.OccupiedBookingID != occupied || room.Revision != int64(len(events[i])) {
			return bookingIntegrity("room materialized state does not reconcile")
		}
	}
	return nil
}
