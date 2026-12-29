package enterprise

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/world"
)

const CalendarFormat = "sahara-synthetic-calendar-v1"

var ErrCalendar = errors.New("invalid synthetic calendar or fact")

// CalendarSpec describes a bounded synthetic world. Approval references are
// lab labels. The CLI requires an independent digest argument for publication.
type CalendarSpec struct {
	Format            string         `json:"format"`
	Source            string         `json:"source"`
	Binding           Binding        `json:"binding"`
	Generation        int            `json:"generation"`
	ParentSHA256      string         `json:"parent_sha256,omitempty"`
	Approval          string         `json:"approval_ref"`
	Seed              uint64         `json:"seed"`
	Language          string         `json:"language"`
	TimeZone          string         `json:"time_zone"`
	StartDate         string         `json:"start_date"`
	Through           string         `json:"through"`
	AuthorizedThrough string         `json:"authorized_through"`
	BusinessDays      []string       `json:"business_days"`
	Holidays          []string       `json:"holidays"`
	Facts             []CalendarFact `json:"facts"`
}

// A withdrawal corrects one approved interval. Revoking the withdrawal restores
// that interval from its schedule, never from a caller-supplied value.
type CalendarFact struct {
	ID          string    `json:"id"`
	Approval    string    `json:"approval_ref"`
	Template    string    `json:"template"`
	Action      string    `json:"action"`
	Target      string    `json:"target,omitempty"`
	EffectiveAt time.Time `json:"effective_at"`
	ObservedAt  time.Time `json:"observed_at"`
	ReceivedAt  time.Time `json:"received_at"`
	RevisedAt   time.Time `json:"revised_at"`
}

type CalendarObject struct {
	ID        string              `json:"object_id"`
	Template  string              `json:"template"`
	Inventory world.Frozen        `json:"inventory"`
	Input     job.EnterpriseInput `json:"input"`
}

type CalendarRevision struct {
	ObjectID       string             `json:"object_id"`
	Template       string             `json:"template"`
	Edition        int                `json:"edition"`
	Revision       int                `json:"revision"`
	Status         string             `json:"status"`
	Source         string             `json:"source"`
	SourceRef      string             `json:"source_ref"`
	FactID         string             `json:"fact_id,omitempty"`
	EffectiveAt    time.Time          `json:"effective_at"`
	ObservedAt     time.Time          `json:"observed_at"`
	ReceivedAt     time.Time          `json:"received_at"`
	RevisedAt      time.Time          `json:"revised_at"`
	Purchase       *job.PurchaseOrder `json:"purchase,omitempty"`
	PreviousSHA256 string             `json:"previous_sha256,omitempty"`
	SHA256         string             `json:"sha256"`
}

type CalendarDay struct {
	Date          string    `json:"date"`
	Start         time.Time `json:"start"`
	End           time.Time `json:"end"`
	OffsetSeconds int       `json:"utc_offset_seconds"`
	SHA256        string    `json:"sha256"`
}

type CalendarPackage struct {
	Binding       Binding            `json:"binding"`
	Spec          CalendarSpec       `json:"spec"`
	Start         time.Time          `json:"start"`
	End           time.Time          `json:"end"`
	Objects       []CalendarObject   `json:"objects"`
	Days          []CalendarDay      `json:"days"`
	History       []CalendarRevision `json:"history"`
	HistorySHA256 string             `json:"history_sha256"`
	SHA256        string             `json:"sha256"`
}

func SyntheticCalendar(b Binding) CalendarSpec {
	return CalendarSpec{
		Format: CalendarFormat, Source: "synthetic", Binding: b, Generation: 1, Approval: "synthetic-calendar-01",
		Seed: 37, Language: "zh-CN", TimeZone: "America/New_York", StartDate: "2027-02-22",
		Through: "2027-04-06", AuthorizedThrough: "2027-06-30",
		BusinessDays: []string{"mon", "tue", "wed", "thu", "fri"}, Holidays: []string{"2027-03-01", "2027-03-29"}, Facts: []CalendarFact{},
	}
}

func (s *CalendarSpec) UnmarshalJSON(raw []byte) error {
	type plain CalendarSpec
	var candidate plain
	var shape map[string]any
	if Decode(bytes.NewReader(raw), &candidate) != nil || json.Unmarshal(raw, &shape) != nil || shape == nil || !metadataKeys(shape, false) {
		return ErrCalendar
	}
	*s = CalendarSpec(candidate)
	return nil
}

func calendarLabel(id string) bool {
	return validID(id) && strings.HasPrefix(id, "synthetic-") && len(id) > len("synthetic-")
}

func calendarObject(spec CalendarSpec, template string, until time.Time) (CalendarObject, *job.Enterprise, error) {
	input := job.EnterpriseInput{
		Version: job.EnterpriseVersion, Site: spec.Binding.Site, Region: spec.Binding.Region, Language: spec.Language,
		Template: template, Organization: "Synthetic Workshop", Industry: "software", Size: "medium", Seed: spec.Seed,
		StartDate: spec.StartDate, TimeZone: spec.TimeZone, BusinessDays: spec.BusinessDays, ScheduleDays: 1,
		SnapshotMins: 6, MaxEvents: 87, PlacementUntil: until, Rolling: true,
	}
	if template == "purchase-review" {
		input.Purchase = job.DefaultPurchase()
		input.Steps = job.PurchaseSteps()
	}
	base, err := scenario.SynthesizeEnterprise(input, 1)
	if err != nil {
		return CalendarObject{}, nil, errors.Join(ErrCalendar, err)
	}
	primary := "asset-" + template
	inventory := world.Input{
		Version: world.Version, Site: input.Site, Revision: 1,
		Workflow: &world.Workflow{PrimaryAsset: primary, UpstreamData: "asset-index", SnapshotAsset: "asset-backup"},
		Assets: []world.Asset{
			{ID: primary, Alias: template, Kind: "service"},
			{ID: "asset-index", Alias: "approved-input", Kind: "data"},
			{ID: "asset-backup", Alias: "review-copy", Kind: "device"},
		},
		Roles: []world.Role{
			{ID: "role-inspect", Alias: "inspect", Permissions: []string{"read_metadata", "preview_object"}},
			{ID: "role-review", Alias: "review", Permissions: []string{"read_metadata", "review_receipt"}},
			{ID: "role-backup", Alias: "archive", Permissions: []string{"read_metadata"}},
		},
		Assignments:  []world.Assignment{{Asset: primary, Role: "role-inspect"}, {Asset: primary, Role: "role-review"}, {Asset: "asset-backup", Role: "role-backup"}},
		Dependencies: []world.Dependency{{From: primary, To: "asset-index", Kind: "reads"}, {From: "asset-backup", To: "asset-index", Kind: "backs_up"}},
	}
	bound, frozen, err := scenario.PrepareInventory(base, inventory, input.Site)
	if err != nil {
		return CalendarObject{}, nil, errors.Join(ErrCalendar, err)
	}
	history := bound.Workflow.Enterprise
	id := digest([4]string{spec.Binding.Key(), template, primary, history.ObjectID})
	return CalendarObject{ID: id, Template: template, Inventory: frozen, Input: history.Input}, history, nil
}

// Reuse ProjectAt's existing prefix and rolling schedules. Walking backwards
// from each effective instant avoids guessing a daily event count or sampling
// intervals that could miss a short-lived approval.
func scheduledRevisions(obj CalendarObject, e *job.Enterprise, day CalendarDay) ([]CalendarRevision, error) {
	var entries []CalendarRevision
	source := "inventory_schedule"
	if day.Date != e.Input.StartDate {
		source = "inventory_rolling_schedule"
	}
	cursor := day.End.Add(-time.Nanosecond)
	for {
		view, n := e.ProjectAt("http", cursor)
		if n == 0 || view.EffectiveAt == nil || view.EffectiveAt.Before(day.Start) {
			break
		}
		at := view.EffectiveAt.UTC()
		if len(entries) >= e.Input.MaxEvents || at.After(cursor) || view.SourceEvent == "" || view.InventorySHA256 != obj.Inventory.SHA256 ||
			!slices.Contains([]string{"approved", "held", "withdrawn", "reapproved", "expired"}, view.Status) {
			return nil, ErrCalendar
		}
		entries = append(entries, CalendarRevision{ObjectID: obj.ID, Template: obj.Template, Edition: view.Edition, Status: view.Status,
			Source: source, SourceRef: view.SourceEvent, EffectiveAt: at, ObservedAt: at, ReceivedAt: at, RevisedAt: at})
		cursor = at.Add(-time.Nanosecond)
	}
	if len(entries) == 0 || entries[0].Status != "expired" {
		return nil, ErrCalendar
	}
	slices.Reverse(entries)
	return entries, nil
}

// At selects valid time and knowledge time independently. A late correction
// does not change an earlier snapshot or displace a later effective state.
func (p CalendarPackage) At(template string, effectiveAt, knownAt time.Time) (CalendarRevision, bool) {
	if effectiveAt.Before(p.Start) || !effectiveAt.Before(p.End) || knownAt.Before(effectiveAt) {
		return CalendarRevision{}, false
	}
	var found CalendarRevision
	for _, r := range p.History {
		if r.RevisedAt.After(knownAt) {
			break
		}
		if r.Template == template && !r.EffectiveAt.After(effectiveAt) && !r.EffectiveAt.Before(found.EffectiveAt) {
			found = r
		}
	}
	if found.Purchase != nil {
		order := *found.Purchase
		found.Purchase = &order
	}
	return found, found.Revision > 0
}

func (p *CalendarPackage) addFacts() error {
	seen := map[string]CalendarFact{}
	used := map[string]bool{}
	revoked := map[string]bool{}
	scheduled := p.History
	for i, f := range p.Spec.Facts {
		if _, dup := seen[f.ID]; dup || !calendarLabel(f.ID) || !calendarLabel(f.Approval) ||
			f.EffectiveAt.Before(p.Start) || !f.EffectiveAt.Before(p.End) ||
			f.ObservedAt.Before(f.EffectiveAt) || f.ReceivedAt.Before(f.ObservedAt) || f.RevisedAt.Before(f.ReceivedAt) ||
			!f.RevisedAt.Before(p.End) || (i > 0 && !f.RevisedAt.After(p.Spec.Facts[i-1].RevisedAt)) {
			return ErrCalendar
		}
		f.EffectiveAt = f.EffectiveAt.UTC()
		f.ObservedAt = f.ObservedAt.UTC()
		f.ReceivedAt = f.ReceivedAt.UTC()
		f.RevisedAt = f.RevisedAt.UTC()
		p.Spec.Facts[i] = f
		var state CalendarRevision
		for _, r := range scheduled {
			if r.Template == f.Template && !r.EffectiveAt.After(f.EffectiveAt) && !r.EffectiveAt.Before(state.EffectiveAt) {
				state = r
			}
		}
		if state.Status != "approved" && state.Status != "reapproved" {
			return ErrCalendar
		}
		switch f.Action {
		case "withdraw":
			if f.Target != "" || used[state.SourceRef] {
				return ErrCalendar
			}
			used[state.SourceRef] = true
			state.Status = "withdrawn"
		case "revoke":
			original, ok := seen[f.Target]
			if !ok || original.Action != "withdraw" || original.Template != f.Template || !original.EffectiveAt.Equal(f.EffectiveAt) ||
				f.ObservedAt.Before(original.RevisedAt) || revoked[f.Target] {
				return ErrCalendar
			}
			revoked[f.Target] = true
		default:
			return ErrCalendar
		}
		seen[f.ID] = f
		state.Source = "approved_" + f.Action
		state.SourceRef = digest(f)
		state.FactID = f.ID
		state.EffectiveAt = f.EffectiveAt
		state.ObservedAt = f.ObservedAt
		state.ReceivedAt = f.ReceivedAt
		state.RevisedAt = f.RevisedAt
		p.History = append(p.History, state)
	}
	return nil
}

func calendarOrder(a, b CalendarRevision) int {
	if n := a.RevisedAt.Compare(b.RevisedAt); n != 0 {
		return n
	}
	if n := cmp.Compare(a.Template, b.Template); n != 0 {
		return n
	}
	// The calendar precedes an explicit correction at the same instant.
	return cmp.Compare(a.FactID, b.FactID)
}

func (p *CalendarPackage) seal() error {
	if len(p.Objects) != 2 || p.Objects[0].Template != "purchase-review" || p.Objects[1].Template != "artifact-search" ||
		p.Objects[0].Input.Purchase == nil || p.Objects[0].Input.Purchase.Validate("purchase-review") != nil {
		return ErrCalendar
	}
	slices.SortFunc(p.History, calendarOrder)
	previous := map[string]string{}
	numbers := map[string]int{}
	dayRefs := make([][]string, len(p.Days))
	for i := range p.History {
		r := &p.History[i]
		if r.Source == "" || !calendarDigest(r.SourceRef) || r.EffectiveAt.After(r.ObservedAt) ||
			r.ObservedAt.After(r.ReceivedAt) || r.ReceivedAt.After(r.RevisedAt) || !r.RevisedAt.Before(p.End) {
			return ErrCalendar
		}
		numbers[r.ObjectID]++
		r.Revision = numbers[r.ObjectID]
		r.PreviousSHA256 = previous[r.ObjectID]
		r.Purchase = nil
		if r.Template == "purchase-review" {
			if r.ObjectID != p.Objects[0].ID {
				return ErrCalendar
			}
			r.Purchase = p.Objects[0].Input.Purchase.Order(r.Edition, r.Revision, r.Status)
		} else if r.Template != "artifact-search" || r.ObjectID != p.Objects[1].ID {
			return ErrCalendar
		}
		r.SHA256 = ""
		r.SHA256 = digest(*r)
		previous[r.ObjectID] = r.SHA256
		di, ok := slices.BinarySearchFunc(p.Days, r.EffectiveAt, func(day CalendarDay, at time.Time) int {
			if day.End.Compare(at) <= 0 {
				return -1
			}
			if day.Start.After(at) {
				return 1
			}
			return 0
		})
		if !ok {
			return ErrCalendar
		}
		dayRefs[di] = append(dayRefs[di], r.SHA256)
	}
	for i := range p.Days {
		if len(dayRefs[i]) == 0 {
			return ErrCalendar
		}
		p.Days[i].SHA256 = digest(dayRefs[i])
	}
	p.HistorySHA256 = digest(p.History)
	p.SHA256 = ""
	p.SHA256 = digest(*p)
	return nil
}

func CompileCalendar(b Binding, spec CalendarSpec) (CalendarPackage, error) {
	parsed, err := ParseBinding(b.Key())
	if err != nil || parsed != b || b != spec.Binding {
		return CalendarPackage{}, ErrScope
	}
	if spec.Format != CalendarFormat || spec.Source != "synthetic" || !calendarLabel(spec.Approval) || spec.Seed == 0 ||
		spec.Generation < 1 || spec.Generation > 64 || (spec.Generation == 1 && spec.ParentSHA256 != "") ||
		(spec.Generation > 1 && !calendarDigest(spec.ParentSHA256)) || len(spec.Facts) > 256 || len(spec.Holidays) > 366 ||
		spec.TimeZone == "" || spec.TimeZone == "Local" || len(spec.TimeZone) > 64 {
		return CalendarPackage{}, ErrCalendar
	}
	loc, err := time.LoadLocation(spec.TimeZone)
	if err != nil {
		return CalendarPackage{}, ErrCalendar
	}
	parse := func(raw string) time.Time {
		day, err := time.ParseInLocation(time.DateOnly, raw, loc)
		if err != nil || day.Format(time.DateOnly) != raw || day.Year() < 2020 || day.Year() > 2099 {
			return time.Time{}
		}
		return day
	}
	first, last, bound := parse(spec.StartDate), parse(spec.Through), parse(spec.AuthorizedThrough)
	if first.IsZero() || last.Before(first) || bound.Before(last) || bound.After(first.AddDate(1, 0, 0)) {
		return CalendarPackage{}, ErrCalendar
	}
	spec.Holidays = append([]string{}, spec.Holidays...)
	spec.Facts = append([]CalendarFact{}, spec.Facts...)
	slices.Sort(spec.Holidays)
	for i, label := range spec.Holidays {
		date := parse(label)
		if !date.After(first) || date.After(bound) || (i > 0 && label == spec.Holidays[i-1]) {
			return CalendarPackage{}, ErrCalendar
		}
	}
	p := CalendarPackage{Binding: b, Spec: spec, Start: first.UTC(), End: last.AddDate(0, 0, 1).UTC()}
	var engines []*job.Enterprise
	for _, template := range []string{"purchase-review", "artifact-search"} {
		obj, engine, err := calendarObject(spec, template, bound.AddDate(0, 0, 1).UTC())
		if err != nil {
			return CalendarPackage{}, err
		}
		p.Objects = append(p.Objects, obj)
		engines = append(engines, engine)
	}
	p.Spec.BusinessDays = slices.Clone(p.Objects[0].Input.BusinessDays)
	weekdays := []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}
	for date := first; !date.After(last); date = date.AddDate(0, 0, 1) {
		// Reject zones with an ambiguous civil-day boundary rather than
		// silently assigning a transition to a neighbouring local date.
		if date.Hour() != 0 || date.Minute() != 0 || date.AddDate(0, 0, 1).Hour() != 0 {
			return CalendarPackage{}, ErrCalendar
		}
		label := date.Format(time.DateOnly)
		if !slices.Contains(p.Spec.BusinessDays, weekdays[date.Weekday()]) || slices.Contains(spec.Holidays, label) {
			continue
		}
		_, offset := date.Zone()
		day := CalendarDay{Date: label, Start: date.UTC(), End: date.AddDate(0, 0, 1).UTC(), OffsetSeconds: offset}
		p.Days = append(p.Days, day)
		for i, engine := range engines {
			entries, err := scheduledRevisions(p.Objects[i], engine, day)
			if err != nil {
				return CalendarPackage{}, err
			}
			p.History = append(p.History, entries...)
		}
	}
	if len(p.Days) == 0 || p.addFacts() != nil {
		return CalendarPackage{}, ErrCalendar
	}
	if err := p.seal(); err != nil {
		return CalendarPackage{}, err
	}
	return p, nil
}

// Validate replays an external candidate from the supplied scope. Use the
// approved SHA256 separately when accepting a package from another process.
func (p CalendarPackage) Validate(b Binding) error {
	if p.Binding != b || p.Spec.Binding != b {
		return ErrScope
	}
	expected, err := CompileCalendar(b, p.Spec)
	if err != nil || expected.SHA256 != p.SHA256 {
		return ErrCalendar
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return ErrCalendar
	}
	canonical, err := json.Marshal(expected)
	if err != nil || !bytes.Equal(raw, canonical) {
		return ErrCalendar
	}
	return nil
}
