package control

import (
	"errors"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
)

type syntheticCalendar struct {
	TimeZone        string   `json:"time_zone"`
	BusinessDays    []string `json:"business_days"`
	ClosedDates     []string `json:"closed_dates,omitempty"`
	ScheduleDays    int      `json:"schedule_days"`
	SnapshotMinutes int      `json:"snapshot_minutes"`
}

func (c *syntheticCalendar) resolve(date string) (syntheticCalendar, time.Time, error) {
	if c == nil {
		c = &syntheticCalendar{TimeZone: "UTC", BusinessDays: []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}, ScheduleDays: 7, SnapshotMinutes: 5}
	}
	if !slices.Contains([]string{"UTC", "Asia/Shanghai", "Europe/Berlin", "America/New_York"}, c.TimeZone) {
		return syntheticCalendar{}, time.Time{}, errors.New("unsupported calendar zone")
	}
	location, err := time.LoadLocation(c.TimeZone)
	if err != nil {
		return syntheticCalendar{}, time.Time{}, err
	}
	start, err := time.ParseInLocation(time.DateOnly, date, location)
	return *c, start, err
}

type calendarPoint struct {
	UTC         time.Time             `json:"utc"`
	Local       string                `json:"local"`
	Kind        string                `json:"kind"`
	HTTP        calendarState         `json:"http"`
	SSH         calendarState         `json:"ssh"`
	MCP         calendarState         `json:"mcp"`
	Maintenance *job.MaintenanceOrder `json:"maintenance,omitempty"`
}

type calendarState struct {
	Status          string              `json:"status"`
	Edition         int                 `json:"edition"`
	Revision        int                 `json:"revision"`
	Snapshot        time.Time           `json:"snapshot"`
	PreviewAllowed  *bool               `json:"preview_allowed,omitempty"`
	InventoryAccess *calendarAccess     `json:"inventory_access,omitempty"`
	Purchase        *job.PurchaseOrder  `json:"purchase,omitempty"`
	Steps           []job.StepStatus    `json:"steps,omitempty"`
	Measures        []job.ReviewMeasure `json:"measures,omitempty"`
}

type calendarAccess struct {
	ReadMetadata      bool `json:"read_metadata"`
	PreviewObject     bool `json:"preview_object"`
	ReviewReceipt     bool `json:"review_receipt"`
	UpstreamReady     bool `json:"upstream_ready"`
	SnapshotAvailable bool `json:"snapshot_available"`
}

type calendarDay struct {
	Date   string          `json:"date"`
	Closed bool            `json:"closed,omitempty"`
	Points []calendarPoint `json:"points"`
}

// Each
// state is evaluated at the event instant with the installed job projector.
func previewCalendar(e *job.Enterprise) ([]calendarDay, error) {
	location, err := time.LoadLocation(e.Input.TimeZone)
	if err != nil {
		return nil, err
	}
	start, err := time.ParseInLocation(time.DateOnly, e.Input.StartDate, location)
	if err != nil {
		return nil, err
	}
	days := make([]calendarDay, e.Input.ScheduleDays)
	index := make(map[string]int)
	for i := range days {
		date := start.AddDate(0, 0, i).Format(time.DateOnly)
		days[i] = calendarDay{Date: date, Closed: slices.Contains(e.Input.ClosedDates, date), Points: []calendarPoint{}}
		index[date] = i
	}
	for _, event := range e.Events {
		local := event.At.In(location)
		i, ok := index[local.Format(time.DateOnly)]
		if !ok {
			continue
		}
		point := calendarPoint{UTC: event.At, Local: local.Format("15:04 -07:00"), Kind: event.Kind}
		state := func(protocol string) calendarState {
			view, revision := e.ProjectAt(protocol, event.At)
			if protocol == "http" && view.Record != nil {
				point.Maintenance = view.Record.Maintenance
			}
			var access *calendarAccess
			if a := view.InventoryAccess; a != nil {
				access = &calendarAccess{a.ReadMetadata, a.PreviewObject, a.ReviewReceipt, a.UpstreamReady, a.SnapshotAvailable}
			}
			s := calendarState{
				InventoryAccess: access,
				Status:          view.Status, Edition: view.Edition, Revision: revision, Snapshot: view.SnapshotAt,
				PreviewAllowed: view.PreviewAllowed,
			}
			if view.Record != nil {
				s.Purchase, s.Steps, s.Measures = view.Record.Purchase, view.Record.Steps, view.Record.Measures
			}
			return s
		}
		point.HTTP, point.SSH, point.MCP = state("http"), state("ssh"), state("mcp")
		days[i].Points = append(days[i].Points, point)
	}
	return days, nil
}
