package world

import (
	"cmp"
	"fmt"
	"slices"
)

// Independently rebuild asset availability, completed service and inspection
// schedules from the immutable genesis and ordered ticket records. The
// validator also reconstructs technician occupancy from actual attempt data.
func validateMaintenanceState(spec MaintenanceSpec, state MaintenanceState) error {
	normal, genesis, err := initializeMaintenance(spec)
	if err != nil || ledgerDigest(normal) != ledgerDigest(spec) || state.Version != spec.Version || state.WorldID != spec.WorldID ||
		state.Site != spec.Site || state.Clock < spec.Clock || state.Clock > maxLedgerClock || state.Revision < 0 || state.Revision > MaxLedgerEvents ||
		len(state.Assets) != len(genesis.Assets) || len(state.Actors) != len(genesis.Actors) || len(state.Tickets) > maxMaintenanceTickets || state.Tickets == nil {
		return maintenanceIntegrity("state does not match genesis")
	}
	for i, actor := range state.Actors {
		if actor.MaintenanceActorSpec != genesis.Actors[i].MaintenanceActorSpec {
			return maintenanceIntegrity("actor identity changed")
		}
	}
	for i, asset := range state.Assets {
		if asset.MaintenanceAssetSpec != genesis.Assets[i].MaintenanceAssetSpec {
			return maintenanceIntegrity("asset identity changed")
		}
	}
	var reservations, actual []maintenanceSlot
	activeTechnicians := map[string]bool{}
	for i, ticket := range state.Tickets {
		if !ledgerID(ticket.ID, "ticket") || i > 0 && state.Tickets[i-1].ID >= ticket.ID || !validMaintenanceKind(ticket.Kind) ||
			ticket.Minutes < 5 || ticket.Minutes > 480 || ticket.CreatedAt < spec.Clock || ticket.CreatedAt > state.Clock ||
			ticket.CreatedRevision < 1 || ticket.CreatedRevision > state.Revision || ticket.Revision < 1 || ticket.Revision > state.Revision-ticket.CreatedRevision+1 ||
			ticket.Deadline <= ticket.CreatedAt+ticket.Minutes*60 || ticket.Deadline > ticket.CreatedAt+maxLedgerDue || ticket.Deadline > maxLedgerClock ||
			ticket.Attempts == nil || len(ticket.Attempts) > maxMaintenanceAttempts {
			return maintenanceIntegrity("invalid ticket identity, capacity or time")
		}
		owner, asset := state.actorIndex(ticket.RequesterID), state.assetIndex(ticket.AssetID)
		if owner < 0 || asset < 0 || state.Actors[owner].Role != maintenanceRequester {
			return maintenanceIntegrity("invalid ticket owner or asset")
		}
		if terminalMaintenance(ticket.Status) {
			if ticket.ClosedAt < ticket.CreatedAt || ticket.ClosedAt > state.Clock || ticket.Revision <= 1 || ticket.ClosedRevision < ticket.CreatedRevision+ticket.Revision-1 || ticket.ClosedRevision > state.Revision ||
				ticket.Status == MaintenanceExpired && ticket.ClosedAt < ticket.Deadline || ticket.Status != MaintenanceExpired && ticket.ClosedAt >= ticket.Deadline {
				return maintenanceIntegrity("invalid terminal ticket time")
			}
		} else if ticket.ClosedAt != 0 || ticket.ClosedRevision != 0 || ticket.Deadline <= state.Clock {
			return maintenanceIntegrity("open ticket has terminal or expired state")
		}
		if err := validateMaintenanceAttempts(state, ticket, state.Assets[asset].Trade); err != nil {
			return err
		}
		for _, attempt := range ticket.Attempts {
			if attempt.StartedAt == 0 {
				continue
			}
			end := attempt.FinishedAt
			if end == 0 {
				end = min(state.Clock, attempt.End)
				if attempt.OutcomeAt != 0 {
					end = min(attempt.OutcomeAt, attempt.End)
				}
			}
			if end > attempt.StartedAt {
				actual = append(actual, maintenanceSlot{attempt.TechnicianID, attempt.StartedAt, end})
			}
		}
		if ticket.Status == MaintenanceScheduled || ticket.Status == MaintenanceActive {
			latest := ticket.Attempts[len(ticket.Attempts)-1]
			if ticket.Status == MaintenanceActive {
				if activeTechnicians[latest.TechnicianID] {
					return maintenanceIntegrity("technician has multiple active jobs")
				}
				activeTechnicians[latest.TechnicianID] = true
			}
			reservations = append(reservations, maintenanceSlot{latest.TechnicianID, latest.Start, latest.End})
		}
	}
	if !maintenanceSlotsDistinct(reservations) || !maintenanceSlotsDistinct(actual) {
		return maintenanceIntegrity("overlapping technician bookings or work")
	}
	return reconcileMaintenanceAssets(genesis, state)
}

func maintenanceIntegrity(message string) error {
	return fmt.Errorf("%w: %s", ErrLedgerIntegrity, message)
}

type maintenanceSlot struct {
	technician string
	start, end int64
}

func maintenanceSlotsDistinct(slots []maintenanceSlot) bool {
	slices.SortFunc(slots, func(a, b maintenanceSlot) int {
		if n := cmp.Compare(a.technician, b.technician); n != 0 {
			return n
		}
		return cmp.Compare(a.start, b.start)
	})
	for i := 1; i < len(slots); i++ {
		if slots[i].technician == slots[i-1].technician && slots[i].start < slots[i-1].end {
			return false
		}
	}
	return true
}

func validateMaintenanceAttempts(state MaintenanceState, ticket MaintenanceTicket, trade string) error {
	var latest MaintenanceAttempt
	for i, attempt := range ticket.Attempts {
		tech := state.actorIndex(attempt.TechnicianID)
		if tech < 0 || state.Actors[tech].Role != maintenanceTechnician || state.Actors[tech].Trade != trade ||
			attempt.BookedAt < ticket.CreatedAt || attempt.BookedAt > state.Clock || attempt.Start < attempt.BookedAt || attempt.Start > maxLedgerClock ||
			attempt.End != attempt.Start+ticket.Minutes*60 || attempt.End >= ticket.Deadline || i > 0 && attempt.BookedAt < latest.OutcomeAt {
			return maintenanceIntegrity("invalid technician or booking")
		}
		if attempt.StartedAt != 0 && (attempt.StartedAt < attempt.Start || attempt.StartedAt >= attempt.End || attempt.StartedAt > state.Clock) {
			return maintenanceIntegrity("invalid recorded work start")
		}
		if attempt.FinishedAt == 0 {
			if attempt.WorkMinutes != 0 {
				return maintenanceIntegrity("work minutes without finish")
			}
		} else if attempt.StartedAt == 0 || attempt.WorkMinutes <= 0 || attempt.WorkMinutes > ticket.Minutes || attempt.FinishedAt < attempt.StartedAt+attempt.WorkMinutes*60 ||
			attempt.FinishedAt > attempt.End || attempt.FinishedAt > state.Clock {
			return maintenanceIntegrity("invalid recorded work finish")
		}
		if i+1 < len(ticket.Attempts) && attempt.Outcome != "returned" && attempt.Outcome != "voided" {
			return maintenanceIntegrity("new attempt without prior release")
		}
		if err := validateMaintenanceOutcome(state, ticket, attempt); err != nil {
			return err
		}
		latest = attempt
	}
	if terminalMaintenance(ticket.Status) && latest.OutcomeAt > ticket.ClosedAt {
		return maintenanceIntegrity("attempt outcome after ticket close")
	}
	switch ticket.Status {
	case MaintenanceRequested, MaintenanceRejected:
		if len(ticket.Attempts) == 0 {
			return nil
		}
	case MaintenanceApproved:
		if latest.Outcome == "" || latest.Outcome == "returned" || latest.Outcome == "voided" {
			return nil
		}
	case MaintenanceScheduled, MaintenanceActive, MaintenanceReview:
		if latest.Outcome != "pending" {
			break
		}
		if ticket.Status == MaintenanceReview {
			if latest.FinishedAt > 0 {
				return nil
			}
		} else if i := state.actorIndex(latest.TechnicianID); i >= 0 && state.Actors[i].Active {
			if ticket.Status == MaintenanceScheduled && latest.StartedAt == 0 && state.Clock < latest.End {
				return nil
			}
			if ticket.Status == MaintenanceActive && latest.StartedAt > 0 && latest.FinishedAt == 0 && state.Clock <= latest.End {
				return nil
			}
		}
	case MaintenanceCompleted:
		if latest.Outcome == "accepted" && latest.OutcomeAt == ticket.ClosedAt {
			return nil
		}
	case MaintenanceInterrupted:
		if latest.Outcome == "interrupted" && latest.OutcomeAt == ticket.ClosedAt && latest.FinishedAt == 0 {
			return nil
		}
	case MaintenanceCancelled:
		if latest.Outcome == "" || latest.Outcome == "returned" || latest.Outcome == "voided" {
			return nil
		}
	case MaintenanceExpired:
		if latest.Outcome == "" || latest.Outcome == "returned" || latest.Outcome == "voided" || latest.Outcome == "interrupted" {
			return nil
		}
	}
	return maintenanceIntegrity("attempt history and ticket status disagree")
}

func validateMaintenanceOutcome(state MaintenanceState, ticket MaintenanceTicket, attempt MaintenanceAttempt) error {
	if attempt.Outcome == "pending" {
		if attempt.OutcomeAt == 0 && attempt.ReviewerID == "" {
			return nil
		}
		return maintenanceIntegrity("pending attempt has an outcome")
	}
	if attempt.OutcomeAt < attempt.BookedAt || attempt.OutcomeAt < attempt.StartedAt || attempt.OutcomeAt < attempt.FinishedAt || attempt.OutcomeAt > state.Clock {
		return maintenanceIntegrity("attempt outcome has invalid time")
	}
	switch attempt.Outcome {
	case "voided":
		if attempt.StartedAt == 0 && attempt.ReviewerID == "" {
			return nil
		}
	case "interrupted":
		if attempt.StartedAt != 0 && attempt.ReviewerID == "" {
			return nil
		}
	case "accepted", "returned":
		reviewer := state.actorIndex(attempt.ReviewerID)
		if attempt.FinishedAt > 0 && attempt.OutcomeAt < ticket.Deadline && reviewer >= 0 && state.Actors[reviewer].Role == maintenanceVerifier {
			return nil
		}
	}
	return maintenanceIntegrity("invalid attempt outcome")
}

func reconcileMaintenanceAssets(genesis, state MaintenanceState) error {
	chronological := slices.Clone(state.Tickets)
	slices.SortFunc(chronological, func(a, b MaintenanceTicket) int { return cmp.Compare(a.CreatedRevision, b.CreatedRevision) })
	last := make(map[string]MaintenanceTicket, len(state.Assets))
	assets := slices.Clone(genesis.Assets)
	for i, ticket := range chronological {
		if i > 0 && ticket.CreatedRevision == chronological[i-1].CreatedRevision {
			return maintenanceIntegrity("duplicate ticket creation revision")
		}
		if previous, found := last[ticket.AssetID]; found && (!terminalMaintenance(previous.Status) || previous.ClosedRevision >= ticket.CreatedRevision || previous.ClosedAt > ticket.CreatedAt) {
			return maintenanceIntegrity("asset had overlapping maintenance tickets")
		}
		last[ticket.AssetID] = ticket
		asset := &assets[state.assetIndex(ticket.AssetID)]
		if ticket.Kind == MaintenancePreventive && !asset.Serviceable {
			return maintenanceIntegrity("preventive maintenance for unavailable asset")
		}
		if ticket.Kind == MaintenanceCorrective {
			asset.Serviceable = false
		}
		for _, attempt := range ticket.Attempts {
			if attempt.StartedAt != 0 {
				asset.Serviceable = false
			}
		}
		if ticket.Status == MaintenanceCompleted {
			asset.Serviceable, asset.LastServiceAt = true, ticket.ClosedAt
			asset.CompletedJobs++
			if ticket.Kind == MaintenancePreventive {
				asset.NextInspectionAt = ticket.ClosedAt + asset.InspectionInterval
			}
			if asset.NextInspectionAt > maxLedgerClock {
				return maintenanceIntegrity("inspection schedule exceeds supported time")
			}
		}
	}
	if !slices.Equal(assets, state.Assets) {
		return maintenanceIntegrity("asset service state does not reconcile with tickets")
	}
	return nil
}
