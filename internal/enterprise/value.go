package enterprise

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

const ValueFormat = "sahara-task-value-v1"

var ErrTaskValue = errors.New("invalid synthetic task value journal")

// Costs are incremental charges per unique operation. All four labor fields
// are in minutes. Currency is integral thousandths of CNY, never a float.
type ValueCost struct {
	Review     int64 `json:"review_minutes"`
	Supplement int64 `json:"supplement_minutes"`
	Withdrawal int64 `json:"withdrawal_minutes"`
	Duplicate  int64 `json:"duplicate_notice_minutes"`
	Model      int64 `json:"model_millicny"`
	Retention  int64 `json:"retention_millicny"`
}

func (c *ValueCost) UnmarshalJSON(raw []byte) error {
	type wire ValueCost
	var fields map[string]any
	var v wire
	if json.Unmarshal(raw, &fields) != nil || len(fields) != 6 || !metadataKeys(fields, false) || json.Unmarshal(raw, &v) != nil {
		return ErrTaskValue
	}
	for _, name := range []string{"review_minutes", "supplement_minutes", "withdrawal_minutes", "duplicate_notice_minutes", "model_millicny", "retention_millicny"} {
		if _, ok := fields[name]; !ok {
			return ErrTaskValue
		}
	}
	*c = ValueCost(v)
	return nil
}

func (c ValueCost) valid() bool {
	for _, v := range []int64{c.Review, c.Supplement, c.Withdrawal, c.Duplicate} {
		if v < 0 || v > 1440 {
			return false
		}
	}
	return c.Model >= 0 && c.Retention >= 0 && c.Model <= 100000000 && c.Retention <= 100000000
}

func (c *ValueCost) add(x ValueCost) {
	c.Review += x.Review
	c.Supplement += x.Supplement
	c.Withdrawal += x.Withdrawal
	c.Duplicate += x.Duplicate
	c.Model += x.Model
	c.Retention += x.Retention
}

type ValueTotals struct {
	Known   ValueCost `json:"known_costs"`
	Missing int       `json:"unpriced_operations"`
	Minutes int64     `json:"known_minutes"`
	Total   *int64    `json:"total_millicny"`
}

func (t *ValueTotals) add(c *ValueCost) {
	if c == nil {
		t.Missing++
		return
	}
	t.Known.add(*c)
}
func (t *ValueTotals) finish(rate int64) {
	c := t.Known
	t.Minutes = c.Review + c.Supplement + c.Withdrawal + c.Duplicate
	if t.Missing == 0 {
		cost := t.Minutes*rate + c.Model + c.Retention
		t.Total = &cost
	}
}

// Origin is always the owning E09 scope, not the region forwarding a copy.
// A root is the first matched E26 step. Estimates and unknown observations
// never become roots merely because a session is present.
type ValueEvent struct {
	Scope    EventScope `json:"origin"`
	Template string     `json:"template"`
	ID       string     `json:"event_id"`
	Kind     string     `json:"kind"`
	At       time.Time  `json:"observed_at"`
	Received time.Time  `json:"received_at"`
	Root     string     `json:"root,omitempty"`
	Session  string     `json:"estimated_session,omitempty"`
	Case     string     `json:"case,omitempty"`
	Revision int        `json:"revision,omitempty"`
	Status   string     `json:"status,omitempty"`
	Evidence string     `json:"retained_event,omitempty"`
	Reviewer int        `json:"review_slot,omitempty"`
	Cost     *ValueCost `json:"cost,omitempty"`
}

type ValueBatch struct {
	Format    string       `json:"format"`
	Source    string       `json:"source"`
	Mode      string       `json:"mode"`
	From      time.Time    `json:"from"`
	Until     time.Time    `json:"until"`
	Known     time.Time    `json:"known_at"`
	Regions   []string     `json:"regions"`
	LaborRate int64        `json:"labor_millicny_per_minute"`
	Events    []ValueEvent `json:"events"`
}

type ValueTaskAudit struct {
	Scope    EventScope  `json:"origin"`
	Root     string      `json:"root"`
	Case     string      `json:"case,omitempty"`
	Revision int         `json:"revision"`
	State    string      `json:"state"`
	Events   []string    `json:"event_ids"`
	Costs    ValueTotals `json:"costs"`
}

type ValueGroup struct {
	Region          string           `json:"region"`
	Template        string           `json:"template"`
	Period          string           `json:"period"`
	From            time.Time        `json:"from"`
	Until           time.Time        `json:"until"`
	Tasks           int              `json:"independent_tasks"`
	Valid           int              `json:"correct_closed"`
	Withdrawn       int              `json:"withdrawn"`
	Incorrect       int              `json:"incorrect_closed"`
	Estimated       int              `json:"estimated_sessions"`
	Missing         int              `json:"unidentified_observations"`
	Unresolved      int              `json:"unresolved_tasks"`
	PerHundred      *float64         `json:"correct_cases_per_100_tasks"`
	MinutesPerClose *float64         `json:"minutes_per_correct_close"`
	Costs           ValueTotals      `json:"verified_task_costs"`
	Excluded        ValueTotals      `json:"estimated_or_missing_costs"`
	Audit           []ValueTaskAudit `json:"audit"`
}

type ValueReport struct {
	Format     string       `json:"format"`
	Source     string       `json:"source"`
	Authorized bool         `json:"field_authorized"`
	Known      time.Time    `json:"known_at"`
	LaborRate  int64        `json:"labor_millicny_per_minute"`
	Submitted  int          `json:"submitted"`
	Replayed   int          `json:"replayed"`
	Deferred   int          `json:"after_watermark"`
	Groups     []ValueGroup `json:"groups"`
}

func (e ValueEvent) valid() bool {
	if !e.Scope.Valid() || e.Scope.Tenant != "synthetic" || e.Scope.Region != e.Scope.Residency || !calendarLabel(e.Scope.Site) ||
		!calendarLabel(e.Scope.Lineage) || !slices.Contains(capabilityLines[:], e.Template) || !calendarLabel(e.ID) ||
		e.At.Year() < 1970 || e.Received.Year() > 9999 || e.Received.Before(e.At) || e.Cost != nil && !e.Cost.valid() {
		return false
	}
	if e.Kind != "case" && (e.Case != "" || e.Revision != 0 || e.Status != "" || e.Evidence != "" || e.Reviewer != 0) {
		return false
	}
	if e.Kind != "estimate" && e.Session != "" {
		return false
	}
	switch e.Kind {
	case "root":
		return e.Root == e.ID
	case "work":
		return calendarLabel(e.Root) && e.ID != e.Root
	case "estimate":
		return e.Root == "" && calendarLabel(e.Session)
	case "missing":
		return e.Root == ""
	case "case":
		if !calendarLabel(e.Root) || !calendarLabel(e.Case) || e.ID == e.Root || e.Revision < 1 || e.Reviewer < 1 || e.Reviewer > 9999 {
			return false
		}
		switch e.Status {
		case "correct":
			return e.Evidence == e.Root
		case "open", "incorrect", "withdrawn", "reopened":
			return e.Evidence == ""
		}
	}
	return false
}

func valueTransition(prev, next string) bool {
	switch prev {
	case "":
		return next == "open"
	case "open", "reopened":
		return next == "correct" || next == "incorrect" || next == "withdrawn"
	case "correct", "incorrect":
		return next == "withdrawn" || next == "reopened"
	case "withdrawn":
		return next == "reopened"
	}
	return false
}

type valueKey struct{ region, template, period string }
type valueTask struct {
	root    ValueEvent
	entries []ValueEvent
}

func valueIdentity(scope EventScope, id string) eventKey {
	return eventKey{scope.Tenant, scope.Site, scope.Lineage, id}
}

// Value cohorts are assigned once by root observation time. Later accounting,
// withdrawals and case decisions follow the root into its original period.
// Received time controls what was known at each independently chosen cutoff.
func ReconcileValue(b ValueBatch) (ValueReport, error) {
	var bad ValueReport
	if b.Format != ValueFormat || b.Mode != "replay" || b.Source != "synthetic" || b.From.Year() < 1970 || b.Known.Year() > 9999 ||
		!b.From.Before(b.Until) || b.Known.Before(b.Until) || b.Until.Sub(b.From) > 90*24*time.Hour || b.Until.Sub(b.From)%(2*time.Second) != 0 ||
		len(b.Regions) < 1 || len(b.Regions) > 12 || !uniqueIDs(b.Regions) || b.LaborRate < 1 || b.LaborRate > 1000000 || len(b.Events) > 10000 || b.Events == nil {
		return bad, ErrTaskValue
	}
	b.From, b.Until, b.Known = b.From.UTC(), b.Until.UTC(), b.Known.UTC()
	mid := b.From.Add(b.Until.Sub(b.From) / 2)
	r := ValueReport{Format: ValueFormat, Source: b.Source, Known: b.Known, LaborRate: b.LaborRate, Submitted: len(b.Events)}
	groups := map[valueKey]int{}
	regions := slices.Clone(b.Regions)
	slices.Sort(regions)
	for _, region := range regions {
		if !calendarLabel(region) {
			return bad, ErrTaskValue
		}
		for _, line := range capabilityLines {
			for _, period := range []string{"previous", "current"} {
				from, until := b.From, mid
				if period == "current" {
					from, until = mid, b.Until
				}
				groups[valueKey{region, line, period}] = len(r.Groups)
				r.Groups = append(r.Groups, ValueGroup{Region: region, Template: line, Period: period, From: from, Until: until, Audit: []ValueTaskAudit{}})
			}
		}
	}
	cohort := func(e ValueEvent) *ValueGroup {
		period := "previous"
		if !e.At.Before(mid) {
			period = "current"
		}
		return &r.Groups[groups[valueKey{e.Scope.Region, e.Template, period}]]
	}
	seen := map[eventKey]ValueEvent{}
	homes := map[eventKey]Binding{}
	tasks := map[eventKey]*valueTask{}
	sessions := map[eventKey]ValueEvent{}
	var pending []ValueEvent
	for _, e := range b.Events {
		e.At, e.Received = e.At.UTC(), e.Received.UTC()
		if !e.valid() || !slices.Contains(regions, e.Scope.Region) || e.At.Before(b.From) {
			return bad, ErrTaskValue
		}
		if e.Received.After(b.Known) {
			r.Deferred++
			continue
		}
		home := valueIdentity(e.Scope, "")
		if old, ok := homes[home]; ok && old != e.Scope.Binding {
			return bad, ErrTaskValue
		}
		homes[home] = e.Scope.Binding
		key := valueIdentity(e.Scope, e.ID)
		if old, ok := seen[key]; ok {
			// The first reception is immutable. A copy may have a later delivery time.
			duplicate := e
			duplicate.Received = old.Received
			if digest(old) != digest(duplicate) {
				return bad, ErrTaskValue
			}
			r.Replayed++
			continue
		}
		seen[key] = e
		if e.Kind == "work" || e.Kind == "case" {
			pending = append(pending, e)
			continue
		}
		if !e.At.Before(b.Until) {
			return bad, ErrTaskValue
		}
		switch e.Kind {
		case "root":
			tasks[key] = &valueTask{root: e}
		case "missing":
			g := cohort(e)
			g.Missing++
			g.Excluded.add(e.Cost)
		case "estimate":
			k := valueIdentity(e.Scope, e.Session)
			prior, ok := sessions[k]
			if ok && prior.Template != e.Template {
				return bad, ErrTaskValue
			}
			if !ok || e.At.Before(prior.At) {
				sessions[k] = e
			}
			cohort(e).Excluded.add(e.Cost)
		}
	}
	for _, e := range sessions {
		cohort(e).Estimated++
	}
	for _, e := range pending {
		task := tasks[valueIdentity(e.Scope, e.Root)]
		if task == nil || task.root.Template != e.Template || e.At.Before(task.root.At) {
			return bad, ErrTaskValue
		}
		task.entries = append(task.entries, e)
	}
	cases := map[eventKey]eventKey{}
	for key, task := range tasks {
		g := cohort(task.root)
		a := ValueTaskAudit{Scope: task.root.Scope, Root: task.root.ID, State: "no_case", Events: []string{task.root.ID}}
		a.Costs.add(task.root.Cost)
		g.Costs.add(task.root.Cost)
		slices.SortFunc(task.entries, func(x, y ValueEvent) int {
			if d := x.At.Compare(y.At); d != 0 {
				return d
			}
			if x.Revision != y.Revision {
				if x.Revision < y.Revision {
					return -1
				}
				return 1
			}
			return strings.Compare(x.ID, y.ID)
		})
		prior := ""
		for _, e := range task.entries {
			a.Events = append(a.Events, e.ID)
			a.Costs.add(e.Cost)
			g.Costs.add(e.Cost)
			if e.Kind != "case" {
				continue
			}
			caseKey := valueIdentity(e.Scope, e.Case)
			if linked, found := cases[caseKey]; found && linked != key {
				return bad, ErrTaskValue
			}
			if a.Case != "" && a.Case != e.Case || e.Revision != a.Revision+1 || !valueTransition(prior, e.Status) {
				return bad, ErrTaskValue
			}
			cases[caseKey] = key
			a.Revision, a.Case, a.State, prior = e.Revision, e.Case, e.Status, e.Status
		}
		g.Tasks++
		switch a.State {
		case "correct":
			g.Valid++
		case "withdrawn":
			g.Withdrawn++
		case "incorrect":
			g.Incorrect++
		default:
			g.Unresolved++
		}
		a.Costs.finish(b.LaborRate)
		g.Audit = append(g.Audit, a)
	}
	for i := range r.Groups {
		g := &r.Groups[i]
		slices.SortFunc(g.Audit, func(a, b ValueTaskAudit) int {
			if a.Scope.Binding != b.Scope.Binding {
				return strings.Compare(a.Scope.Key(), b.Scope.Key())
			}
			if a.Scope.Lineage != b.Scope.Lineage {
				return strings.Compare(a.Scope.Lineage, b.Scope.Lineage)
			}
			return strings.Compare(a.Root, b.Root)
		})
		g.Costs.finish(b.LaborRate)
		g.Excluded.finish(b.LaborRate)
		if g.Tasks > 0 {
			n := 100 * float64(g.Valid) / float64(g.Tasks)
			g.PerHundred = &n
		}
		if g.Valid > 0 && g.Costs.Missing == 0 {
			v := float64(g.Costs.Minutes) / float64(g.Valid)
			g.MinutesPerClose = &v
		}
	}
	return r, nil
}
