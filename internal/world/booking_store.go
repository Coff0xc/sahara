package world

import "context"

const bookingDatabase = "booking-ledger.db"
const bookingApplicationID = 0x5348424c // SHBL

type BookingEvent struct {
	WorldID        string         `json:"world_id"`
	Sequence       int64          `json:"sequence"`
	Actor          string         `json:"actor"`
	Role           LedgerRole     `json:"role"`
	Command        BookingCommand `json:"command"`
	EffectiveAt    int64          `json:"effective_at_unix_seconds"`
	ObservedAt     int64          `json:"observed_at_unix_nanoseconds"`
	ChangedObjects []string       `json:"changed_objects"`
	BeforeSHA256   string         `json:"before_sha256"`
	AfterSHA256    string         `json:"after_sha256"`
	PreviousSHA256 string         `json:"previous_sha256"`
	SHA256         string         `json:"sha256"`
}

func (event BookingEvent) digest() string { event.SHA256 = ""; return ledgerDigest(event) }

func bookingEvent(r domainReceipt[BookingCommand]) BookingEvent {
	return BookingEvent{WorldID: r.WorldID, Sequence: r.Sequence, Actor: r.Actor, Role: r.Role,
		Command: r.Command, EffectiveAt: r.EffectiveAt, ObservedAt: r.ObservedAt, ChangedObjects: r.Changed,
		BeforeSHA256: r.BeforeSHA256, AfterSHA256: r.AfterSHA256, PreviousSHA256: r.PreviousSHA256, SHA256: r.SHA256}
}

func (event BookingEvent) ledgerReceipt() domainReceipt[BookingCommand] {
	return domainReceipt[BookingCommand]{WorldID: event.WorldID, Sequence: event.Sequence, Actor: event.Actor, Role: event.Role,
		Command: event.Command, EffectiveAt: event.EffectiveAt, ObservedAt: event.ObservedAt, Changed: event.ChangedObjects,
		BeforeSHA256: event.BeforeSHA256, AfterSHA256: event.AfterSHA256, PreviousSHA256: event.PreviousSHA256, SHA256: event.SHA256}
}

type BookingPreview struct {
	WorldID        string         `json:"world_id"`
	Actor          string         `json:"actor"`
	Role           LedgerRole     `json:"role"`
	Command        BookingCommand `json:"command"`
	BeforeSHA256   string         `json:"before_sha256"`
	AfterSHA256    string         `json:"after_sha256"`
	ChangedObjects []string       `json:"changed_objects"`
	NextState      BookingState   `json:"next_state"`
}

type BookingLedger struct {
	*domainLedger[BookingSpec, BookingState, BookingCommand, BookingEvent]
}

var bookingDomain = domainLedgerSpec[BookingSpec, BookingState, BookingCommand, BookingEvent]{
	filename: bookingDatabase, applicationID: bookingApplicationID, version: BookingVersion,
	initialize: initializeBooking, validate: validateBookingState, reduce: reduceBooking, event: bookingEvent,
}

func CreateBooking(ctx context.Context, dir string, spec BookingSpec, tokens map[string]string) (*BookingLedger, error) {
	ledger, err := createDomainLedger(ctx, dir, spec, tokens, bookingDomain)
	if err != nil {
		return nil, err
	}
	return &BookingLedger{ledger}, nil
}

func OpenBooking(ctx context.Context, dir string) (*BookingLedger, error) {
	ledger, err := openDomainLedger(ctx, dir, bookingDomain)
	if err != nil {
		return nil, err
	}
	return &BookingLedger{ledger}, nil
}

// The operational and audit roles retain the complete synthetic authority.
// A guest receives a read-only projection of their own account/records and
// public room condition, never the identity of an unrelated occupant or
// housekeeping staff. Authoritative receipt digests are still computed over
// the full state and independently compared by the audit role.
func (ledger *BookingLedger) Snapshot(ctx context.Context, cred LedgerCredential) (BookingState, error) {
	state, err := ledger.domainLedger.Snapshot(ctx, cred)
	if err != nil {
		return BookingState{}, err
	}
	actor, found := state.ledgerActor(cred.Actor)
	if !found {
		return BookingState{}, ErrLedgerPermission
	}
	if actor.Role == BookingGuest {
		state = bookingGuestView(state, actor.ID)
	}
	return state, nil
}

func bookingGuestView(state BookingState, guestID string) BookingState {
	guest := state.Actors[state.actorIndex(guestID)]
	bookings := []BookingRecord{}
	owned := map[string]bool{}
	for _, booking := range state.Bookings {
		if booking.GuestID == guestID {
			bookings = append(bookings, booking)
			owned[booking.ID] = true
		}
	}
	rooms := make([]BookingRoom, len(state.Rooms))
	copy(rooms, state.Rooms)
	for i := range rooms {
		if !owned[rooms[i].OccupiedBookingID] {
			rooms[i].OccupiedBookingID = ""
		}
		rooms[i].Cleanings = []BookingCleaning{}
	}
	state.Actors, state.Bookings, state.Rooms = []BookingActor{guest}, bookings, rooms
	return state
}

func (ledger *BookingLedger) Preview(ctx context.Context, cred LedgerCredential, cmd BookingCommand) (BookingPreview, error) {
	p, err := ledger.preview(ctx, cred, cmd)
	if err != nil {
		return BookingPreview{}, err
	}
	if p.Role == BookingGuest {
		p.NextState = bookingGuestView(p.NextState, p.Actor)
	}
	return BookingPreview{WorldID: p.WorldID, Actor: p.Actor, Role: p.Role, Command: p.Command,
		BeforeSHA256: p.BeforeSHA256, AfterSHA256: p.AfterSHA256, ChangedObjects: p.Changed, NextState: p.NextState}, nil
}
