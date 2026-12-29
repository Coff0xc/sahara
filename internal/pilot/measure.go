package pilot

import "time"

// DailyEvidence is a local, redacted worksheet. Explicit empty arrays attest
// zero reported activity in their category. Omitted categories are unknown.
// An independent witness must still inspect provenance and completeness.
type DailyEvidence struct {
	Plan       string        `json:"plan_sha256"`
	Day        int           `json:"day"`
	LoadStart  int64         `json:"load_from_utc"`
	LoadEnd    int64         `json:"load_until_utc"`
	Writes     []DecisionRow `json:"writes"`
	Alerts     []DecisionRow `json:"alerts"`
	Handoff    DecisionRow   `json:"handoff"`
	Labor      []LaborRow    `json:"maintenance"`
	Boundaries []BoundaryRow `json:"boundaries"`
	Drill      *RecoveryRows `json:"drill,omitempty"`
}

type DecisionRow struct {
	ID     string `json:"id_sha256"`
	At     int64  `json:"at_utc"`
	Result string `json:"result"`
}
type LaborRow struct {
	ID    string `json:"id_sha256"`
	From  int64  `json:"from_utc"`
	Until int64  `json:"until_utc"`
}
type BoundaryRow struct {
	DecisionRow
	From int `json:"from"`
	To   int `json:"to"`
}
type RecoveryRows struct {
	Start     int64    `json:"start_unix_ms"`
	End       int64    `json:"end_unix_ms"`
	Rollback  string   `json:"rollback"`
	Recovered []string `json:"recovered_ids"`
}

// Measure counts successful writes for throughput and conflicts separately.
// If a drill is provided, every acknowledged ID in this load window belongs
// to the frozen recovery set. The recovered set cannot add or repeat IDs.
func (e DailyEvidence) Measure(p Plan, pin, digest string) (Measurements, error) {
	bad := func() (Measurements, error) { return Measurements{}, ErrPolicy }
	if e.Plan != pin || e.Day < 1 || e.Day > Days || e.Writes == nil || e.Alerts == nil || e.Labor == nil || e.Boundaries == nil {
		return bad()
	}
	from := p.Spec.Start + int64(e.Day-1)*DaySeconds
	until := from + DaySeconds
	if until > time.Now().Unix() || e.LoadStart < from || e.LoadEnd > until || e.LoadStart >= e.LoadEnd {
		return bad()
	}
	m := Measurements{Plan: pin, Day: e.Day, Evidence: digest, Seconds: e.LoadEnd - e.LoadStart, Conflicts: new(int64), Minutes: new(int64), Alerts: new(int64), Effective: new(int64), Handoff: e.Handoff.Result, Checks: []BoundaryCheck{}}
	seen := map[string]bool{}
	add := func(id string, at int64) bool {
		if !hexID(id, 64) || seen[id] || at < from || at >= until {
			return false
		}
		seen[id] = true
		return true
	}
	if !add(e.Handoff.ID, e.Handoff.At) {
		return bad()
	}
	confirmed := map[string]bool{}
	for _, r := range e.Writes {
		if !add(r.ID, r.At) || r.At < e.LoadStart || r.At >= e.LoadEnd {
			return bad()
		}
		switch r.Result {
		case "acknowledged":
			confirmed[r.ID] = true
			m.Writes++
		case "conflict":
			(*m.Conflicts)++
		default:
			return bad()
		}
	}
	for _, r := range e.Alerts {
		if !add(r.ID, r.At) || r.Result != "effective" && r.Result != "ineffective" {
			return bad()
		}
		(*m.Alerts)++
		if r.Result == "effective" {
			(*m.Effective)++
		}
	}
	var seconds int64
	for _, r := range e.Labor {
		if !add(r.ID, r.From) || r.Until <= r.From || r.Until > until {
			return bad()
		}
		seconds += r.Until - r.From
	}
	*m.Minutes = (seconds + 59) / 60
	groups := map[[2]int]int{}
	for _, r := range e.Boundaries {
		if !add(r.ID, r.At) || r.At < e.LoadStart || r.At >= e.LoadEnd || r.Result != "denied" && r.Result != "allowed" {
			return bad()
		}
		k := [2]int{r.From, r.To}
		i, ok := groups[k]
		if !ok {
			i = len(m.Checks)
			if i >= 56 {
				return bad()
			}
			groups[k] = i
			m.Checks = append(m.Checks, BoundaryCheck{From: r.From, To: r.To, Crossed: new(int64)})
		}
		m.Checks[i].Decisions++
		if r.Result == "allowed" {
			(*m.Checks[i].Crossed)++
		}
	}
	if d := e.Drill; d != nil {
		if d.Start < e.LoadEnd*1000 || d.End <= d.Start || d.End > until*1000 || d.Recovered == nil {
			return bad()
		}
		for _, id := range d.Recovered {
			if !confirmed[id] {
				return bad()
			}
			delete(confirmed, id)
		}
		n := int64(len(d.Recovered))
		m.Recovery = &Drill{RecoveryMS: d.End - d.Start, Acknowledged: m.Writes, Recovered: &n, Rollback: d.Rollback}
	}
	if !m.valid(p, pin, e.Day) {
		return bad()
	}
	return m, nil
}
