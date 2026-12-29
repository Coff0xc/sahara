package control

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/scenario"
)

func TestScenarioCalendarZonesAndSnapshots(t *testing.T) {
	f := newControlFixture(t)
	const path = "/api/v1/scenario-workflow-preview"
	input := syntheticScenarioTemplate{Name: "artifact-search", Site: "synthetic", StartDate: "2027-03-13", Language: "en", Revision: 1}
	for _, test := range []struct {
		zone, date string
		offsets    []string
		hours      []int
	}{
		{"Asia/Shanghai", "2027-03-13", []string{"+08:00", "+08:00"}, []int{1, 1}},
		{"America/New_York", "2027-03-13", []string{"-05:00", "-04:00"}, []int{14, 13}},
		{"America/New_York", "2027-11-06", []string{"-04:00", "-05:00"}, []int{13, 14}},
		{"Europe/Berlin", "2027-03-27", []string{"+01:00", "+02:00"}, []int{8, 7}},
		{"Europe/Berlin", "2027-10-30", []string{"+02:00", "+01:00"}, []int{7, 8}},
	} {
		input.StartDate = test.date
		input.Calendar = &syntheticCalendar{TimeZone: test.zone, BusinessDays: []string{"sat", "sun"}, ScheduleDays: 3, SnapshotMinutes: 5}
		res := f.request(t, "POST", path, f.admin, map[string]any{"template": input})
		var reply struct {
			Days []calendarDay `json:"business_calendar"`
			Spec scenario.Spec `json:"spec"`
		}
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &reply) != nil || len(reply.Days) != 3 || len(reply.Days[2].Points) != 0 {
			t.Fatal("calendar", test.zone, res.Code)
		}
		for i := 0; i < 2; i++ {
			points := reply.Days[i].Points
			if len(points) != 6 || points[2].Kind != "approved" || points[2].UTC.Hour() != test.hours[i] || points[2].Local != "09:00 "+test.offsets[i] {
				t.Fatal("time zone", test.zone, i, points)
			}
			edited := points[3]
			if !reflect.DeepEqual(edited.HTTP, edited.MCP) || edited.HTTP.Status != "withdrawn" || edited.SSH.Status != "approved" || edited.SSH.Revision+1 != edited.HTTP.Revision || !edited.SSH.Snapshot.Equal(edited.UTC.Add(-4*time.Minute)) {
				t.Fatal("state mismatch", test.zone, i, edited)
			}
			projection := scenario.ProjectReview(reply.Spec.Workflow.Enterprise, edited.UTC)
			if projection == nil || projection.Current.Status != edited.HTTP.Status || projection.Current.Edition != edited.HTTP.Edition || projection.Current.Revision != edited.MCP.Revision {
				t.Fatal("status mismatch")
			}
		}
		start, err := time.LoadLocation(test.zone)
		if err != nil {
			t.Fatal(err)
		}
		localDate, _ := time.ParseInLocation(time.DateOnly, test.date, start)
		if !reply.Spec.Placements[0].ExpiresAt.Equal(localDate.AddDate(0, 0, 30)) {
			t.Fatal("placement did not follow calendar")
		}
		custom := f.request(t, "POST", path, f.admin, map[string]any{"spec": reply.Spec})
		if custom.Code != 200 || !strings.Contains(custom.Body.String(), "business_calendar") || strings.Contains(custom.Body.String(), "project_name") {
			t.Fatal("custom calendar missing or spec reflected", custom.Code)
		}
	}
	valid := *input.Calendar
	for _, change := range []func(*syntheticCalendar){
		func(p *syntheticCalendar) { p.BusinessDays = nil },
		func(p *syntheticCalendar) { p.BusinessDays = []string{"mon"} },
		func(p *syntheticCalendar) { p.BusinessDays = []string{"sat", "sat"} },
		func(p *syntheticCalendar) { p.ScheduleDays = 15 },
		func(p *syntheticCalendar) { p.SnapshotMinutes = 16 },
		func(p *syntheticCalendar) { p.TimeZone = "invalid" },
	} {
		mutated := valid
		change(&mutated)
		input.Calendar = &mutated
		if r := f.request(t, "POST", path, f.admin, map[string]any{"template": input}); r.Code != 422 {
			t.Fatal("invalid calendar accepted", mutated)
		}
	}
}

func TestScenarioCalendarClosedDates(t *testing.T) {
	f := newControlFixture(t)
	input := syntheticScenarioTemplate{
		Name: "purchase-review", Site: "synthetic", Revision: 1, StartDate: "2027-03-12", Language: "zh-CN",
		Calendar: &syntheticCalendar{TimeZone: "America/New_York", BusinessDays: []string{"fri", "sat", "sun"},
			ScheduleDays: 3, SnapshotMinutes: 6, ClosedDates: []string{"2027-03-13"}},
	}
	preview := func() int {
		res := f.request(t, "POST", "/api/v1/scenario-workflow-preview", f.admin, map[string]any{"template": input})
		if res.Code == 200 {
			var reply struct {
				Days []calendarDay `json:"business_calendar"`
				Spec scenario.Spec `json:"spec"`
			}
			if json.Unmarshal(res.Body.Bytes(), &reply) != nil || len(reply.Days) != 3 ||
				reply.Days[0].Closed || !reply.Days[1].Closed || len(reply.Days[1].Points) != 0 ||
				reply.Days[2].Closed || len(reply.Days[2].Points) != 6 ||
				reply.Days[2].Points[2].HTTP.Edition != 43 ||
				!reflect.DeepEqual(reply.Spec.Workflow.Enterprise.Input.ClosedDates, input.Calendar.ClosedDates) {
				t.Fatal("closed date missing from preview, spec or edition sequence")
			}
		}
		return res.Code
	}
	if status := preview(); status != 200 {
		t.Fatal(status)
	}
	for _, dates := range [][]string{{input.StartDate}, {"2027-03-13", "2027-03-13"}, {"2027-04-11"}} {
		input.Calendar.ClosedDates = dates
		if status := preview(); status != 422 {
			t.Fatalf("closed dates %v: %d", dates, status)
		}
	}
}

func TestScenarioCalendarDeviceDST(t *testing.T) {
	for _, c := range []struct {
		zone, start, offset string
		duration            time.Duration
	}{
		{"America/New_York", "2027-03-13", "-04:00", 23 * time.Hour},
		{"America/New_York", "2027-11-06", "-05:00", 25 * time.Hour},
		{"Europe/Berlin", "2027-03-27", "+02:00", 23 * time.Hour},
		{"Europe/Berlin", "2027-10-30", "+01:00", 25 * time.Hour},
	} {
		input := syntheticScenarioTemplate{Name: "device-handoff", Site: "local", Language: "en", Revision: 1, Seed: 1, StartDate: c.start,
			Calendar: &syntheticCalendar{TimeZone: c.zone, BusinessDays: []string{"sat", "sun"}, ScheduleDays: 2, SnapshotMinutes: 5}}
		spec, err := input.synthesize()
		if err != nil {
			t.Fatal(err)
		}
		e := spec.Workflow.Enterprise
		days, err := previewCalendar(e)
		if err != nil || len(days) != 2 || len(days[0].Points) != 6 || len(days[1].Points) != 6 {
			t.Fatal("missing shift points")
		}
		points := days[1].Points
		if points[5].UTC.Sub(days[0].Points[5].UTC) != c.duration || points[5].Local != "12:07 "+c.offset {
			t.Fatalf("wrong wall-clock cutoff in %s on %s", c.zone, c.start)
		}
		for i, p := range points {
			allowed := i == 2 || i == 4
			if p.Maintenance == nil || !p.Maintenance.ShiftStart.Equal(points[0].UTC) ||
				!p.Maintenance.ReviewDeadline.Equal(points[5].UTC) || p.HTTP.Edition != 2 || p.HTTP.Revision != 7+i ||
				p.HTTP.PreviewAllowed == nil || *p.HTTP.PreviewAllowed != allowed || p.MCP.PreviewAllowed == nil || *p.MCP.PreviewAllowed != allowed ||
				p.SSH.PreviewAllowed == nil || *p.SSH.PreviewAllowed != allowed {
				t.Fatalf("wrong shift or permission in %s at %s", c.zone, p.Local)
			}
			if (i == 3 || i == 5) && p.SSH.Revision+1 != p.HTTP.Revision {
				t.Fatal("expected stale, ineligible SSH snapshot")
			}
		}
		// The same civil day must have the same order and rights when it
		// falls in the computed continuation rather than the frozen prefix.
		input.Calendar.ScheduleDays = 1
		short, err := input.synthesize()
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range points {
			live, n := short.Workflow.Enterprise.ProjectAt("mcp", p.UTC)
			if live.Status != p.MCP.Status || n != p.MCP.Revision || live.CanPreview() != *p.MCP.PreviewAllowed ||
				live.Record.Maintenance.Number != p.Maintenance.Number || !live.Record.Maintenance.ReviewDeadline.Equal(points[5].UTC) {
				t.Fatal("projected schedule drifted on DST day")
			}
		}
	}
}
