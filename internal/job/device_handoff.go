package job

import (
	"fmt"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/world"
)

const (
	DeviceHandoff     = "device-handoff"
	DeviceOrderKind   = "maintenance_order"
	DeviceReceiptName = "handoff_review"
)

// MaintenanceOrder describes a daily, synthetic equipment inspection. A
// historical snapshot retains its original window, including its upper bound.
type MaintenanceOrder struct {
	Number         string     `json:"number"`
	Equipment      string     `json:"equipment"`
	ShiftStart     time.Time  `json:"shift_start"`
	ReviewDeadline time.Time  `json:"review_deadline"`
	PreviewUntil   *time.Time `json:"preview_until,omitempty"`
	HoldReason     string     `json:"hold_reason,omitempty"`
}

// A reviewed inventory must bind two distinct, individually authorized role
// IDs to the same primary record. A union of permissions across partial roles
// cannot be used to assemble either approval. No real identities are modeled.
func (e Enterprise) reviewBlock(state *world.WorkflowState) string {
	if e.Inventory == nil {
		return "" // Built-in synthetic inspection and review teams.
	}
	switch {
	case state == nil:
		return "workflow_binding_missing"
	case !state.UpstreamReady:
		return "upstream_read_missing"
	case !state.ReadMetadata || !state.PreviewObject:
		return "preview_permission_missing"
	case !state.SnapshotAvailable:
		return "backup_access_unavailable"
	case !state.ReviewReceipt:
		return "review_permission_missing"
	}
	input := e.Inventory.Inventory
	var inspector, reviewer string
	for _, assignment := range input.Assignments {
		if assignment.Asset != state.AssetID {
			continue
		}
		for _, role := range input.Roles {
			if role.ID != assignment.Role || !slices.Contains(role.Permissions, "read_metadata") {
				continue
			}
			preview := slices.Contains(role.Permissions, "preview_object")
			receipt := slices.Contains(role.Permissions, "review_receipt")
			if (preview && reviewer != "" && reviewer != role.ID) || (receipt && inspector != "" && inspector != role.ID) {
				return ""
			}
			if preview {
				inspector = role.ID
			}
			if receipt {
				reviewer = role.ID
			}
			break
		}
	}
	return "independent_roles_missing"
}

func (e Enterprise) DeviceReviewAllowed() bool {
	return e.Input.Template == DeviceHandoff && e.reviewBlock(e.Inventory.WorkflowState()) == ""
}

const deviceRevisions = 6

// The same wall times drive the schedule, the inspection order and the
// upper bound on cross-protocol references. Never offset from UTC midnight.
type deviceShift struct {
	start, report, open, recheck, resume, deadline time.Time
}

func shiftOn(day time.Time) deviceShift {
	at := func(h, m int) time.Time {
		return time.Date(day.Year(), day.Month(), day.Day(), h, m, 0, 0, day.Location()).UTC()
	}
	return deviceShift{at(8, 0), at(8, 45), at(9, 0), at(9, 4), at(10, 0), at(12, 7)}
}

// Both the frozen prefix and the projected continuation use this schedule.
// An ordinal counts working days, including across weekends and DST changes.
func (e Enterprise) deviceDay(day time.Time, edition int, state *world.WorkflowState, add func(time.Time, string, string)) {
	shift := shiftOn(day)
	hold := e.reviewBlock(state)
	missing := hold == "upstream_read_missing" || (e.Input.Seed%5+uint64(edition-1))%5 == 0
	add(shift.start, "inspection_due", "")
	if missing {
		if hold == "" {
			hold = "inspection_report_missing"
		}
		add(shift.report, "inspection_missing", hold)
	} else {
		add(shift.report, "inspection_ready", "")
	}
	if hold != "" {
		add(shift.open, "handoff_blocked", hold)
		add(shift.recheck, "recheck_due", hold)
		add(shift.resume, "recheck_blocked", hold)
		add(shift.deadline, "handoff_overdue", hold)
		return
	}
	add(shift.open, "handoff_open", "")
	add(shift.recheck, "recheck_due", "scheduled_recheck")
	add(shift.resume, "handoff_ready", "")
	add(shift.deadline, "handoff_closed", "")
}

func ValidDeviceRevision(status string, edition, revision int) bool {
	if revision < 1 || edition != (revision-1)/deviceRevisions+1 {
		return false
	}
	switch (revision - 1) % deviceRevisions {
	case 0:
		return status == "inspection_due"
	case 1:
		return status == "inspection_ready" || status == "inspection_missing"
	case 2:
		return status == "handoff_open" || status == "handoff_blocked"
	case 3:
		return status == "recheck_due"
	case 4:
		return status == "handoff_ready" || status == "recheck_blocked"
	case 5:
		return status == "handoff_closed" || status == "handoff_overdue"
	}
	return false
}

// Calculate times from the event's local date, not the observation date.
// Rest days and pre-shift reads still refer to the preceding work order.
func (e Enterprise) deviceRecord(event BusinessEvent, r *BusinessRecord) {
	zone, err := time.LoadLocation(e.Input.TimeZone)
	if err != nil {
		r.Permission = "metadata_only"
		return
	}
	day := event.At.In(zone)
	shift := shiftOn(day)
	order := &MaintenanceOrder{
		Number: fmt.Sprintf("WO-%s-%04d", day.Format("20060102"), event.Edition), Equipment: e.Device,
		ShiftStart: shift.start, ReviewDeadline: shift.deadline, HoldReason: event.Reason,
	}
	r.Maintenance = order
	r.OwnerGroup = "inspection-team"
	r.Location = "maintenance/" + order.Number + "/inspection.json"
	r.Permission = "metadata_only"
	if event.Kind == "handoff_open" || event.Kind == "handoff_ready" {
		until := minTime(order.ReviewDeadline, e.HistoryEnd)
		if event.Kind == "handoff_open" {
			until = minTime(until, shift.recheck)
		}
		order.PreviewUntil = &until
		r.Permission = "preview_only"
	}
}

// CanPreview applies the observation time even to an older SSH snapshot.
// A visible inspection never grants another window or a write capability.
func (v BusinessView) CanPreview() bool {
	switch v.Status {
	case "approved", "reapproved":
		return v.Record == nil || v.Record.Maintenance == nil
	case "handoff_open", "handoff_ready":
		if v.Record == nil || v.Record.Permission != "preview_only" || v.Record.Maintenance == nil {
			return false
		}
		order := v.Record.Maintenance
		return order.PreviewUntil != nil && v.EffectiveAt != nil && !v.ObservedAt.Before(*v.EffectiveAt) &&
			v.ObservedAt.Before(*order.PreviewUntil) && v.ObservedAt.Before(order.ReviewDeadline)
	}
	return false
}
