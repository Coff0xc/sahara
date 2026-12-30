package world

import (
	"cmp"
	"fmt"
	"slices"
)

// Maintenance is a synthetic facility maintenance world. Assets represent
// abstract local inventory records; the application controls no machinery.
const (
	MaintenanceVersion                = 1
	maxMaintenanceTickets             = 1024
	maxMaintenanceAttempts            = 8
	maintenanceRequester   LedgerRole = "requester"
	maintenancePlanner     LedgerRole = "planner"
	maintenanceTechnician  LedgerRole = "technician"
	maintenanceVerifier    LedgerRole = "verifier"
)

type MaintenanceKind string

const (
	MaintenancePreventive MaintenanceKind = "preventive"
	MaintenanceCorrective MaintenanceKind = "corrective"
)

type MaintenanceStatus string

const (
	MaintenanceRequested   MaintenanceStatus = "requested"
	MaintenanceApproved    MaintenanceStatus = "approved"
	MaintenanceScheduled   MaintenanceStatus = "scheduled"
	MaintenanceActive      MaintenanceStatus = "in_progress"
	MaintenanceReview      MaintenanceStatus = "awaiting_review"
	MaintenanceCompleted   MaintenanceStatus = "completed"
	MaintenanceRejected    MaintenanceStatus = "rejected"
	MaintenanceCancelled   MaintenanceStatus = "cancelled"
	MaintenanceExpired     MaintenanceStatus = "expired"
	MaintenanceInterrupted MaintenanceStatus = "interrupted"
)

type MaintenanceAction string

const (
	MaintenanceRequest  MaintenanceAction = "request"
	MaintenanceApprove  MaintenanceAction = "approve"
	MaintenanceReject   MaintenanceAction = "reject"
	MaintenanceSchedule MaintenanceAction = "schedule"
	MaintenanceStart    MaintenanceAction = "start"
	MaintenanceFinish   MaintenanceAction = "finish"
	MaintenanceAccept   MaintenanceAction = "accept-review"
	MaintenanceReturn   MaintenanceAction = "return-review"
	MaintenanceCancel   MaintenanceAction = "cancel"
	MaintenanceAdvance  MaintenanceAction = "advance-clock"
	MaintenanceRevoke   MaintenanceAction = "revoke-actor"
)

// Seconds and minutes are whole integers. Trades are abstract assignment
// categories, not instructions for physical equipment or repair.
type MaintenanceAssetSpec struct {
	ID                 string `json:"id"`
	Trade              string `json:"trade"`
	InspectionInterval int64  `json:"inspection_interval_seconds"`
}

type MaintenanceActorSpec struct {
	LedgerActorSpec
	Trade string `json:"trade,omitempty"`
}

type MaintenanceSpec struct {
	Version int                    `json:"version"`
	WorldID string                 `json:"world_id"`
	Site    string                 `json:"site"`
	Clock   int64                  `json:"clock_unix_seconds"`
	Assets  []MaintenanceAssetSpec `json:"assets"`
	Actors  []MaintenanceActorSpec `json:"actors"`
}

type MaintenanceAsset struct {
	MaintenanceAssetSpec
	Serviceable      bool  `json:"serviceable"`
	CompletedJobs    int64 `json:"completed_jobs"`
	LastServiceAt    int64 `json:"last_service_unix_seconds"`
	NextInspectionAt int64 `json:"next_inspection_unix_seconds"`
}

type MaintenanceActor struct {
	MaintenanceActorSpec
	Active bool `json:"active"`
}

type MaintenanceAttempt struct {
	TechnicianID string `json:"technician_id"`
	BookedAt     int64  `json:"booked_unix_seconds"`
	Start        int64  `json:"start_unix_seconds"`
	End          int64  `json:"end_unix_seconds"`
	StartedAt    int64  `json:"started_unix_seconds,omitempty"`
	FinishedAt   int64  `json:"finished_unix_seconds,omitempty"`
	WorkMinutes  int64  `json:"work_minutes,omitempty"`
	Outcome      string `json:"outcome"`
	OutcomeAt    int64  `json:"outcome_unix_seconds,omitempty"`
	ReviewerID   string `json:"reviewer_id,omitempty"`
}

type MaintenanceTicket struct {
	ID              string               `json:"id"`
	Kind            MaintenanceKind      `json:"kind"`
	RequesterID     string               `json:"requester_id"`
	AssetID         string               `json:"asset_id"`
	Minutes         int64                `json:"requested_minutes"`
	Deadline        int64                `json:"deadline_unix_seconds"`
	CreatedAt       int64                `json:"created_unix_seconds"`
	CreatedRevision int64                `json:"created_revision"`
	Revision        int64                `json:"revision"`
	Status          MaintenanceStatus    `json:"status"`
	Attempts        []MaintenanceAttempt `json:"attempts"`
	ClosedAt        int64                `json:"closed_unix_seconds,omitempty"`
	ClosedRevision  int64                `json:"closed_revision,omitempty"`
}

type MaintenanceState struct {
	Version  int                 `json:"version"`
	WorldID  string              `json:"world_id"`
	Site     string              `json:"site"`
	Clock    int64               `json:"clock_unix_seconds"`
	Revision int64               `json:"revision"`
	Assets   []MaintenanceAsset  `json:"assets"`
	Actors   []MaintenanceActor  `json:"actors"`
	Tickets  []MaintenanceTicket `json:"tickets"`
}

type MaintenanceCommand struct {
	ID                     string            `json:"id"`
	Action                 MaintenanceAction `json:"action"`
	ExpectedWorldRevision  int64             `json:"expected_world_revision"`
	TicketID               string            `json:"ticket_id,omitempty"`
	ExpectedTicketRevision int64             `json:"expected_ticket_revision,omitempty"`
	Kind                   MaintenanceKind   `json:"kind,omitempty"`
	AssetID                string            `json:"asset_id,omitempty"`
	Minutes                int64             `json:"requested_minutes,omitempty"`
	Deadline               int64             `json:"deadline_unix_seconds,omitempty"`
	TechnicianID           string            `json:"technician_id,omitempty"`
	Start                  int64             `json:"start_unix_seconds,omitempty"`
	WorkMinutes            int64             `json:"work_minutes,omitempty"`
	AdvanceTo              int64             `json:"advance_to_unix_seconds,omitempty"`
	TargetActor            string            `json:"target_actor,omitempty"`
}

func maintenanceRoles() []LedgerRole {
	return []LedgerRole{maintenanceRequester, maintenancePlanner, maintenanceTechnician, maintenanceVerifier, LedgerScheduler, LedgerAdmin, LedgerAuditor}
}

func validMaintenanceTrade(trade string) bool {
	return slices.Contains([]string{"general", "mechanical", "facility"}, trade)
}

func validMaintenanceKind(kind MaintenanceKind) bool {
	return kind == MaintenancePreventive || kind == MaintenanceCorrective
}

func terminalMaintenance(status MaintenanceStatus) bool {
	return slices.Contains([]MaintenanceStatus{MaintenanceCompleted, MaintenanceRejected, MaintenanceCancelled, MaintenanceExpired, MaintenanceInterrupted}, status)
}

func initializeMaintenance(spec MaintenanceSpec) (MaintenanceSpec, MaintenanceState, error) {
	if spec.Version != MaintenanceVersion || !ledgerID(spec.WorldID, "world") || !validIdentifier(spec.Site, 32) || spec.Clock <= 0 || spec.Clock > maxLedgerClock ||
		len(spec.Assets) == 0 || len(spec.Assets) > 128 || len(spec.Actors) == 0 || len(spec.Actors) > 128 {
		return MaintenanceSpec{}, MaintenanceState{}, fmt.Errorf("%w: invalid maintenance genesis", ErrLedgerRule)
	}
	spec.Assets = slices.Clone(spec.Assets)
	spec.Actors = slices.Clone(spec.Actors)
	slices.SortFunc(spec.Assets, func(a, b MaintenanceAssetSpec) int { return cmp.Compare(a.ID, b.ID) })
	slices.SortFunc(spec.Actors, func(a, b MaintenanceActorSpec) int { return cmp.Compare(a.ID, b.ID) })
	state := MaintenanceState{Version: spec.Version, WorldID: spec.WorldID, Site: spec.Site, Clock: spec.Clock, Tickets: []MaintenanceTicket{}}
	for i, asset := range spec.Assets {
		if !ledgerID(asset.ID, "asset") || !validMaintenanceTrade(asset.Trade) || asset.InspectionInterval < 24*3600 || asset.InspectionInterval > 365*24*3600 ||
			spec.Clock+asset.InspectionInterval > maxLedgerClock || i > 0 && asset.ID == spec.Assets[i-1].ID {
			return MaintenanceSpec{}, MaintenanceState{}, fmt.Errorf("%w: invalid or duplicate maintenance asset", ErrLedgerRule)
		}
		state.Assets = append(state.Assets, MaintenanceAsset{MaintenanceAssetSpec: asset, Serviceable: true,
			LastServiceAt: spec.Clock, NextInspectionAt: spec.Clock + asset.InspectionInterval})
	}
	roles, trades := map[LedgerRole]bool{}, map[string]bool{}
	for i, actor := range spec.Actors {
		if !ledgerID(actor.ID, "actor") || !slices.Contains(maintenanceRoles(), actor.Role) || i > 0 && actor.ID == spec.Actors[i-1].ID ||
			actor.Role == maintenanceTechnician && !validMaintenanceTrade(actor.Trade) || actor.Role != maintenanceTechnician && actor.Trade != "" {
			return MaintenanceSpec{}, MaintenanceState{}, fmt.Errorf("%w: invalid or duplicate maintenance actor", ErrLedgerRule)
		}
		roles[actor.Role] = true
		if actor.Role == maintenanceTechnician {
			trades[actor.Trade] = true
		}
		state.Actors = append(state.Actors, MaintenanceActor{MaintenanceActorSpec: actor, Active: true})
	}
	for _, role := range maintenanceRoles() {
		if !roles[role] {
			return MaintenanceSpec{}, MaintenanceState{}, fmt.Errorf("%w: missing maintenance role %s", ErrLedgerRule, role)
		}
	}
	for _, asset := range spec.Assets {
		if !trades[asset.Trade] {
			return MaintenanceSpec{}, MaintenanceState{}, fmt.Errorf("%w: no qualified technician for asset trade", ErrLedgerRule)
		}
	}
	return spec, state, nil
}

func (state MaintenanceState) actorIndex(id string) int {
	i, found := slices.BinarySearchFunc(state.Actors, id, func(actor MaintenanceActor, target string) int { return cmp.Compare(actor.ID, target) })
	if !found {
		return -1
	}
	return i
}

func (state MaintenanceState) assetIndex(id string) int {
	i, found := slices.BinarySearchFunc(state.Assets, id, func(asset MaintenanceAsset, target string) int { return cmp.Compare(asset.ID, target) })
	if !found {
		return -1
	}
	return i
}

func (state MaintenanceState) ticketIndex(id string) (int, bool) {
	return slices.BinarySearchFunc(state.Tickets, id, func(ticket MaintenanceTicket, target string) int { return cmp.Compare(ticket.ID, target) })
}

func (state MaintenanceState) ledgerPosition() (string, int64, int64) {
	return state.WorldID, state.Revision, state.Clock
}

func (state MaintenanceState) ledgerActor(id string) (LedgerActor, bool) {
	if i := state.actorIndex(id); i >= 0 {
		return LedgerActor{LedgerActorSpec: state.Actors[i].LedgerActorSpec, Active: state.Actors[i].Active}, true
	}
	return LedgerActor{}, false
}

func (state MaintenanceState) ledgerActorIDs() []string {
	ids := make([]string, 0, len(state.Actors))
	for _, actor := range state.Actors {
		ids = append(ids, actor.ID)
	}
	return ids
}

func (command MaintenanceCommand) ledgerCommandID() string { return command.ID }

func (command MaintenanceCommand) validate() error {
	if !ledgerID(command.ID, "cmd") || command.ExpectedWorldRevision < 0 || command.ExpectedWorldRevision >= MaxLedgerEvents || command.ExpectedTicketRevision < 0 {
		return ErrLedgerRule
	}
	// Every action has an exact allowed payload. Comparing to a reconstructed
	// command guards against accidentally accepting unrelated command fields.
	allowed := MaintenanceCommand{ID: command.ID, Action: command.Action, ExpectedWorldRevision: command.ExpectedWorldRevision}
	switch command.Action {
	case MaintenanceAdvance:
		if command.AdvanceTo <= 0 {
			return ErrLedgerRule
		}
		allowed.AdvanceTo = command.AdvanceTo
	case MaintenanceRevoke:
		if !ledgerID(command.TargetActor, "actor") {
			return ErrLedgerRule
		}
		allowed.TargetActor = command.TargetActor
	case MaintenanceRequest:
		if !ledgerID(command.TicketID, "ticket") || !ledgerID(command.AssetID, "asset") || !validMaintenanceKind(command.Kind) || command.Minutes < 5 || command.Minutes > 480 || command.Deadline <= 0 {
			return ErrLedgerRule
		}
		allowed.TicketID, allowed.AssetID, allowed.Kind, allowed.Minutes, allowed.Deadline = command.TicketID, command.AssetID, command.Kind, command.Minutes, command.Deadline
	default:
		if !ledgerID(command.TicketID, "ticket") || command.ExpectedTicketRevision <= 0 {
			return ErrLedgerRule
		}
		allowed.TicketID, allowed.ExpectedTicketRevision = command.TicketID, command.ExpectedTicketRevision
		switch command.Action {
		case MaintenanceApprove, MaintenanceReject, MaintenanceStart, MaintenanceAccept, MaintenanceReturn, MaintenanceCancel:
		case MaintenanceSchedule:
			if !ledgerID(command.TechnicianID, "actor") || command.Start <= 0 {
				return ErrLedgerRule
			}
			allowed.TechnicianID, allowed.Start = command.TechnicianID, command.Start
		case MaintenanceFinish:
			if command.WorkMinutes <= 0 || command.WorkMinutes > 480 {
				return ErrLedgerRule
			}
			allowed.WorkMinutes = command.WorkMinutes
		default:
			return ErrLedgerRule
		}
	}
	if command != allowed {
		return ErrLedgerRule
	}
	return nil
}

func reduceMaintenance(state MaintenanceState, actorID string, command MaintenanceCommand) (MaintenanceState, []string, error) {
	if err := command.validate(); err != nil {
		return MaintenanceState{}, nil, err
	}
	i := state.actorIndex(actorID)
	if i < 0 || !state.Actors[i].Active {
		return MaintenanceState{}, nil, ErrLedgerPermission
	}
	if state.Revision != command.ExpectedWorldRevision || state.Revision >= MaxLedgerEvents {
		return MaintenanceState{}, nil, ErrLedgerConflict
	}
	actor := state.Actors[i]
	state.Actors = slices.Clone(state.Actors)
	state.Assets = slices.Clone(state.Assets)
	state.Tickets = slices.Clone(state.Tickets)
	for i := range state.Tickets {
		state.Tickets[i].Attempts = slices.Clone(state.Tickets[i].Attempts)
	}
	state.Revision++
	changed := []string{}
	switch command.Action {
	case MaintenanceAdvance:
		if actor.Role != LedgerScheduler {
			return MaintenanceState{}, nil, ErrLedgerPermission
		}
		if command.AdvanceTo <= state.Clock || command.AdvanceTo > maxLedgerClock {
			return MaintenanceState{}, nil, ErrLedgerRule
		}
		state.Clock = command.AdvanceTo
		for i := range state.Tickets {
			if state.expireTicket(&state.Tickets[i]) {
				changed = append(changed, state.Tickets[i].ID)
			}
		}
	case MaintenanceRevoke:
		if actor.Role != LedgerAdmin || actor.ID == command.TargetActor {
			return MaintenanceState{}, nil, ErrLedgerPermission
		}
		target := state.actorIndex(command.TargetActor)
		if target < 0 || !state.Actors[target].Active {
			return MaintenanceState{}, nil, ErrLedgerRule
		}
		state.Actors[target].Active = false
		for i := range state.Tickets {
			ticket := &state.Tickets[i]
			if (ticket.Status == MaintenanceScheduled || ticket.Status == MaintenanceActive) && ticket.Attempts[len(ticket.Attempts)-1].TechnicianID == command.TargetActor {
				state.releaseAttempt(ticket)
				changed = append(changed, ticket.ID)
			}
		}
	case MaintenanceRequest:
		if actor.Role != maintenanceRequester {
			return MaintenanceState{}, nil, ErrLedgerPermission
		}
		if err := state.requestTicket(actor.ID, command); err != nil {
			return MaintenanceState{}, nil, err
		}
		changed = append(changed, command.TicketID)
	default:
		index, found := state.ticketIndex(command.TicketID)
		if !found || state.Tickets[index].Revision != command.ExpectedTicketRevision {
			return MaintenanceState{}, nil, ErrLedgerConflict
		}
		ticket := &state.Tickets[index]
		if terminalMaintenance(ticket.Status) || ticket.Deadline <= state.Clock {
			return MaintenanceState{}, nil, ErrLedgerRule
		}
		if err := state.transitionTicket(ticket, actor, command); err != nil {
			return MaintenanceState{}, nil, err
		}
		ticket.Revision++
		changed = append(changed, ticket.ID)
	}
	return state, changed, nil
}

func (state *MaintenanceState) requestTicket(actorID string, command MaintenanceCommand) error {
	index, found := state.ticketIndex(command.TicketID)
	if found {
		return ErrLedgerConflict
	}
	assetIndex := state.assetIndex(command.AssetID)
	if assetIndex < 0 || len(state.Tickets) >= maxMaintenanceTickets || command.Deadline <= state.Clock+command.Minutes*60 || command.Deadline > state.Clock+maxLedgerDue || command.Deadline > maxLedgerClock {
		return ErrLedgerRule
	}
	asset := &state.Assets[assetIndex]
	if command.Kind == MaintenancePreventive && !asset.Serviceable {
		return ErrLedgerRule
	}
	for _, ticket := range state.Tickets {
		if ticket.AssetID == asset.ID && !terminalMaintenance(ticket.Status) {
			return ErrLedgerConflict
		}
	}
	if command.Kind == MaintenanceCorrective {
		asset.Serviceable = false
	}
	ticket := MaintenanceTicket{ID: command.TicketID, Kind: command.Kind, RequesterID: actorID, AssetID: asset.ID,
		Minutes: command.Minutes, Deadline: command.Deadline, CreatedAt: state.Clock, CreatedRevision: state.Revision, Revision: 1,
		Status: MaintenanceRequested, Attempts: []MaintenanceAttempt{}}
	state.Tickets = slices.Insert(state.Tickets, index, ticket)
	return nil
}

func (state *MaintenanceState) closeTicket(ticket *MaintenanceTicket, status MaintenanceStatus) {
	ticket.Status, ticket.ClosedAt, ticket.ClosedRevision = status, state.Clock, state.Revision
}

// A missed or revoked reservation releases the technician. If work already
// started, the asset stays unavailable and a new corrective ticket is needed.
func (state *MaintenanceState) releaseAttempt(ticket *MaintenanceTicket) {
	attempt := &ticket.Attempts[len(ticket.Attempts)-1]
	attempt.OutcomeAt = state.Clock
	if attempt.StartedAt == 0 {
		attempt.Outcome = "voided"
		ticket.Status = MaintenanceApproved
	} else {
		attempt.Outcome = "interrupted"
		state.closeTicket(ticket, MaintenanceInterrupted)
	}
	ticket.Revision++
}

func (state *MaintenanceState) expireTicket(ticket *MaintenanceTicket) bool {
	if terminalMaintenance(ticket.Status) {
		return false
	}
	if ticket.Deadline <= state.Clock {
		if ticket.Status == MaintenanceScheduled || ticket.Status == MaintenanceActive || ticket.Status == MaintenanceReview {
			attempt := &ticket.Attempts[len(ticket.Attempts)-1]
			attempt.OutcomeAt = state.Clock
			attempt.Outcome = "voided"
			if attempt.StartedAt != 0 {
				attempt.Outcome = "interrupted"
			}
		}
		state.closeTicket(ticket, MaintenanceExpired)
		ticket.Revision++
		return true
	}
	if ticket.Status == MaintenanceScheduled || ticket.Status == MaintenanceActive {
		end := ticket.Attempts[len(ticket.Attempts)-1].End
		if ticket.Status == MaintenanceScheduled && state.Clock >= end || ticket.Status == MaintenanceActive && state.Clock > end {
			state.releaseAttempt(ticket)
			return true
		}
	}
	return false
}

func (state *MaintenanceState) transitionTicket(ticket *MaintenanceTicket, actor MaintenanceActor, command MaintenanceCommand) error {
	asset := &state.Assets[state.assetIndex(ticket.AssetID)]
	switch command.Action {
	case MaintenanceApprove, MaintenanceReject:
		if actor.Role != maintenancePlanner {
			return ErrLedgerPermission
		}
		if ticket.Status != MaintenanceRequested {
			return ErrLedgerRule
		}
		if command.Action == MaintenanceApprove {
			ticket.Status = MaintenanceApproved
		} else {
			state.closeTicket(ticket, MaintenanceRejected)
		}
	case MaintenanceSchedule:
		if actor.Role != maintenancePlanner {
			return ErrLedgerPermission
		}
		if ticket.Status != MaintenanceApproved {
			return ErrLedgerRule
		}
		return state.scheduleTicket(ticket, command)
	case MaintenanceStart, MaintenanceFinish:
		if actor.Role != maintenanceTechnician {
			return ErrLedgerPermission
		}
		if len(ticket.Attempts) == 0 || ticket.Attempts[len(ticket.Attempts)-1].TechnicianID != actor.ID {
			return ErrLedgerPermission
		}
		attempt := &ticket.Attempts[len(ticket.Attempts)-1]
		if command.Action == MaintenanceStart {
			if ticket.Status != MaintenanceScheduled || state.Clock < attempt.Start || state.Clock >= attempt.End {
				return ErrLedgerRule
			}
			// Adjacent half-open reservations may touch at a boundary, but
			// the technician must actually finish a prior active task first.
			for _, other := range state.Tickets {
				if other.Status == MaintenanceActive && other.Attempts[len(other.Attempts)-1].TechnicianID == actor.ID {
					return ErrLedgerConflict
				}
			}
			attempt.StartedAt, ticket.Status, asset.Serviceable = state.Clock, MaintenanceActive, false
		} else {
			if ticket.Status != MaintenanceActive || command.WorkMinutes > ticket.Minutes || state.Clock < attempt.StartedAt+command.WorkMinutes*60 || state.Clock > attempt.End {
				return ErrLedgerRule
			}
			attempt.FinishedAt, attempt.WorkMinutes, ticket.Status = state.Clock, command.WorkMinutes, MaintenanceReview
		}
	case MaintenanceAccept, MaintenanceReturn:
		if actor.Role != maintenanceVerifier {
			return ErrLedgerPermission
		}
		if ticket.Status != MaintenanceReview {
			return ErrLedgerRule
		}
		attempt := &ticket.Attempts[len(ticket.Attempts)-1]
		attempt.OutcomeAt, attempt.ReviewerID = state.Clock, actor.ID
		if command.Action == MaintenanceReturn {
			attempt.Outcome, ticket.Status = "returned", MaintenanceApproved
		} else {
			if ticket.Kind == MaintenancePreventive && state.Clock+asset.InspectionInterval > maxLedgerClock {
				return ErrLedgerRule
			}
			attempt.Outcome = "accepted"
			state.closeTicket(ticket, MaintenanceCompleted)
			asset.Serviceable, asset.LastServiceAt = true, state.Clock
			asset.CompletedJobs++
			if ticket.Kind == MaintenancePreventive {
				asset.NextInspectionAt = state.Clock + asset.InspectionInterval
			}
		}
	case MaintenanceCancel:
		if ticket.Status == MaintenanceRequested {
			if actor.Role != maintenanceRequester || actor.ID != ticket.RequesterID {
				return ErrLedgerPermission
			}
		} else {
			if actor.Role != maintenancePlanner {
				return ErrLedgerPermission
			}
			if ticket.Status != MaintenanceApproved && ticket.Status != MaintenanceScheduled {
				return ErrLedgerRule
			}
			if ticket.Status == MaintenanceScheduled {
				attempt := &ticket.Attempts[len(ticket.Attempts)-1]
				attempt.Outcome, attempt.OutcomeAt = "voided", state.Clock
			}
		}
		state.closeTicket(ticket, MaintenanceCancelled)
	default:
		return ErrLedgerRule
	}
	return nil
}

func (state *MaintenanceState) scheduleTicket(ticket *MaintenanceTicket, command MaintenanceCommand) error {
	tech := state.actorIndex(command.TechnicianID)
	end := command.Start + ticket.Minutes*60
	if tech < 0 || !state.Actors[tech].Active || state.Actors[tech].Role != maintenanceTechnician || state.Actors[tech].Trade != state.Assets[state.assetIndex(ticket.AssetID)].Trade ||
		command.Start < state.Clock || command.Start > maxLedgerClock || end >= ticket.Deadline || len(ticket.Attempts) >= maxMaintenanceAttempts {
		return ErrLedgerRule
	}
	for _, other := range state.Tickets {
		if other.Status != MaintenanceScheduled && other.Status != MaintenanceActive {
			continue
		}
		booked := other.Attempts[len(other.Attempts)-1]
		if booked.TechnicianID == command.TechnicianID && command.Start < booked.End && booked.Start < end {
			return ErrLedgerConflict
		}
	}
	ticket.Attempts = append(ticket.Attempts, MaintenanceAttempt{TechnicianID: command.TechnicianID,
		BookedAt: state.Clock, Start: command.Start, End: end, Outcome: "pending"})
	ticket.Status = MaintenanceScheduled
	return nil
}
