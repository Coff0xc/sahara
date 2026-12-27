package job

import (
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/world"
)

// rollingRevision keeps the published prefix intact. Later business days
// are derived only when observed, within the already approved placement.
func (e Enterprise) rollingRevision(at time.Time, state *world.WorkflowState) (BusinessEvent, string) {
	location, err := time.LoadLocation(e.Input.TimeZone)
	if err != nil || len(e.Events) == 0 {
		return BusinessEvent{}, ""
	}
	start, err := time.ParseInLocation(time.DateOnly, e.Input.StartDate, location)
	if err != nil {
		return BusinessEvent{}, ""
	}
	first := start.AddDate(0, 0, e.Input.ScheduleDays)
	at = minTime(at, e.HistoryEnd.Add(-time.Nanosecond)).In(location)
	if at.Before(first) {
		return BusinessEvent{}, ""
	}
	workday := func(day time.Time) bool {
		return slices.Contains(e.Input.BusinessDays, [...]string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}[day.Weekday()])
	}
	previousWorkday := func(day time.Time) time.Time {
		for day = day.AddDate(0, 0, -1); !day.Before(first) && !workday(day); day = day.AddDate(0, 0, -1) {
		}
		return day
	}
	latestPrefix := e.Events[len(e.Events)-1]
	identity := enterpriseDigest(e.Input)
	dayEvents := func(day time.Time) []BusinessEvent {
		if day.Before(first) {
			return []BusinessEvent{latestPrefix}
		}
		// Count complete weeks at once, then at most six local dates. Use UTC
		// calendar dates for the count so 23- and 25-hour days count once.
		offset := calendarDate(day).Sub(calendarDate(first)) / (24 * time.Hour)
		workdays := int(offset/7) * len(e.Input.BusinessDays)
		for i := int(offset / 7 * 7); i < int(offset); i++ {
			if workday(first.AddDate(0, 0, i)) {
				workdays++
			}
		}
		return e.rollingDay(day, int(offset), workdays, latestPrefix, identity, state)
	}
	day := time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, location)
	if !workday(day) {
		day = previousWorkday(day)
	}
	events := dayEvents(day)
	for len(events) > 0 && events[len(events)-1].At.After(at) {
		events = events[:len(events)-1]
	}
	if len(events) == 0 {
		day = previousWorkday(day)
		events = dayEvents(day)
	}
	event := events[len(events)-1]
	if day.Before(first) {
		// Let the frozen prefix supply its original previous revision.
		return BusinessEvent{}, ""
	}
	var previous string
	if len(events) > 1 {
		previous = events[len(events)-2].ID
	} else {
		earlier := dayEvents(previousWorkday(day))
		previous = earlier[len(earlier)-1].ID
	}
	event.Previous = previous
	return event, previous
}

func (e Enterprise) rollingDay(day time.Time, offset, workdays int, prefix BusinessEvent, identity string, state *world.WorkflowState) []BusinessEvent {
	reviewable := state == nil || state.UpstreamReady && state.ReadMetadata &&
		state.PreviewObject && state.SnapshotAvailable && state.ReviewReceipt
	accessible := state == nil || state.UpstreamReady && state.ReadMetadata && state.PreviewObject
	eventsPerDay := 2
	if e.Input.Template == DeviceHandoff {
		eventsPerDay = deviceRevisions
	} else if reviewable {
		eventsPerDay = 4
	}
	events := make([]BusinessEvent, 0, eventsPerDay)
	at := func(hour, minute int) time.Time {
		return time.Date(day.Year(), day.Month(), day.Day(), hour, minute, 0, 0, day.Location()).UTC()
	}
	add := func(at time.Time, kind, reason string) {
		event := BusinessEvent{Kind: kind, At: at, Reason: reason, Source: "rolling_schedule",
			Edition: prefix.Edition + workdays + 1, Revision: prefix.Revision + workdays*eventsPerDay + len(events) + 1}
		if state != nil {
			event.Source, event.InventorySHA256, event.AssetID = "inventory_rolling_schedule", e.Inventory.SHA256, state.AssetID
		}
		// Rolling identities are addressable by date and ordinal. The projection
		// links to the previous revision without replaying unobserved dates.
		event.ID = enterpriseDigest(struct {
			History string
			Event   BusinessEvent
		}{identity, event})
		events = append(events, event)
	}
	if e.Input.Template == DeviceHandoff {
		e.deviceDay(day, prefix.Edition+workdays+1, state, add)
		return events
	}
	minute := int((e.Input.Seed%30 + uint64(offset)*7) % 30)
	switch {
	case !accessible:
		reason := "preview_permission_missing"
		if !state.UpstreamReady {
			reason = "upstream_read_missing"
		}
		add(at(9, minute), "held", reason)
	case !reviewable:
		add(at(9, minute), "approved", "upstream_ready")
	case (e.Input.Seed%5+uint64(offset))%5 == 0:
		add(at(9, minute), "held", "synthetic_upstream_delay")
		add(at(10, minute), "approved", "upstream_ready")
		add(at(12, minute), "withdrawn", "scheduled_review")
	default:
		add(at(9, minute), "approved", "upstream_ready")
		add(at(10, minute), "withdrawn", "scheduled_review")
		add(at(11, minute), "reapproved", "scheduled_review_completed")
	}
	add(at(18, 0), "expired", "business_day_closed")
	return events
}

func calendarDate(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
