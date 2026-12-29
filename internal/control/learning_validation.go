package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"net/http"
	"regexp"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/agentmark"
	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/risk"
)

// Labels are supplied by the reviewer for one replay. None are promoted to
// a production rule, transmitted to a model or persisted on a live session.
type learningValidation struct {
	Cutoff  int64          `json:"cutoff_unix"`
	Offset  int            `json:"utc_offset_minutes"`
	Shifts  []int          `json:"shift_start_hours,omitempty"`
	Holdout string         `json:"holdout"`
	Tasks   []reviewedTask `json:"tasks"`
}
type reviewedTask struct {
	Sessions []string `json:"sessions"`
	Role     string   `json:"role"`
	Template string   `json:"template"`
	Version  string   `json:"version"`
	Outcome  string   `json:"outcome"`
	Actor    string   `json:"actor"`
	Cycle    string   `json:"cycle"`
	Seconds  int      `json:"review_seconds"`
	Prior    *bool    `json:"prior_hit"`
}
type ruleQuality struct {
	Pattern      string   `json:"pattern"`
	Hits         int      `json:"task_hits"`
	False        int      `json:"false_positives"`
	PerThousand  *float64 `json:"false_per_thousand"`
	Additional   int      `json:"additional_confirmed"`
	PriorUnknown int      `json:"prior_unknown"`
	Repeats      int      `json:"repeats"`
	RepeatRate   *float64 `json:"repeat_fraction,omitempty"`
	Seconds      int      `json:"review_seconds"`
	ReviewBy     int64    `json:"review_by"`
}
type actorGroup struct {
	Tasks      int `json:"tasks"`
	Indicators int `json:"indicators"`
	Abstained  int `json:"abstained"`
	NormalHits int `json:"normal_hits"`
	Denied     int `json:"verified_denials"`
	Unknown    int `json:"permission_unknown"`
}
type historicalShift struct {
	Day    string `json:"local_day"`
	Median int    `json:"median"`
	Tasks  []int  `json:"task_rows"`
}
type baselineResult struct {
	LocalDay   string            `json:"local_day"`
	History    []historicalShift `json:"history,omitempty"`
	Task       int               `json:"task"`
	Status     string            `json:"status"`
	Steps      int               `json:"steps"`
	Shift      int               `json:"shift_start"`
	Median     int               `json:"median,omitempty"`
	Threshold  int               `json:"threshold,omitempty"`
	References []int             `json:"reference_tasks"`
}
type shiftReview struct {
	Abstained    int `json:"abstained"`
	AllConfirmed int `json:"all_confirmed"`
	Scored       int `json:"scored"`
	Flagged      int `json:"flagged"`
	Additional   int `json:"additional"`
	Unknown      int `json:"prior_unknown"`
	Confirmed    int `json:"confirmed"`
	Found        int `json:"found"`
}

type validationReport struct {
	Shifts    map[int]*shiftReview   `json:"shifts"`
	Training  int                    `json:"training_events"`
	Normal    int                    `json:"normal_tasks"`
	Confirmed int                    `json:"confirmed_tasks"`
	Excluded  int                    `json:"incomplete_or_crossing"`
	Limited   bool                   `json:"limited"`
	Quality   []ruleQuality          `json:"rules"`
	Actors    map[string]*actorGroup `json:"actor_groups"`
	Baselines []baselineResult       `json:"baselines"`
	Known     int                    `json:"baseline_confirmed_scored"`
	Detected  int                    `json:"baseline_confirmed_flagged"`
}

var reviewToken = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_@.-]{0,63}$`)

func (v learningValidation) sessions() map[string]int {
	if len(v.Tasks) == 0 || len(v.Tasks) > 1024 || v.Cutoff < 1 || v.Cutoff > time.Now().Unix() || v.Offset < -720 || v.Offset > 840 || !slices.Contains([]string{"", "time", "role", "template"}, v.Holdout) {
		return nil
	}
	for i, h := range v.Shifts {
		if h < 0 || h > 23 || i > 0 && h <= v.Shifts[i-1] {
			return nil
		}
	}
	ids := map[string]int{}
	for i, x := range v.Tasks {
		if len(x.Sessions) < 1 || len(x.Sessions) > 16 || x.Seconds < 0 || x.Seconds > 86400 ||
			!reviewToken.MatchString(x.Role) || !reviewToken.MatchString(x.Template) || !reviewToken.MatchString(x.Version) ||
			!slices.Contains([]string{"human", "script", "agent", "mixed", "unknown"}, x.Actor) ||
			!slices.Contains([]string{"normal", "inspection", "training", "retry", "manual", "confirmed"}, x.Outcome) ||
			!slices.Contains([]string{"", "regular", "holiday", "release", "outage"}, x.Cycle) {
			return nil
		}
		for _, id := range x.Sessions {
			if !casework.ValidID(id) || ids[id] != 0 {
				return nil
			}
			ids[id] = i + 1
		}
	}
	return ids
}

func (s *Server) validateLearning(w http.ResponseWriter, r *http.Request, v learningValidation) {
	ids := v.sessions()
	if ids == nil {
		api.Error(w, 422, "invalid_validation_samples")
		return
	}
	if !s.learner.busy.CompareAndSwap(false, true) {
		api.Error(w, 409, "learning_busy")
		return
	}
	defer s.learner.busy.Store(false)
	ctx, cancel := context.WithTimeout(r.Context(), 22*time.Second)
	defer cancel()
	history, limited, err := s.history(ctx)
	if err != nil {
		s.storageError(w, err)
		return
	}
	active := map[string]int{}
	for _, event := range history {
		if ids[event.Session] > 0 {
			active[event.Session]++
		}
	}
	raw, _ := json.Marshal(ids)
	rows, err := s.Store.DB.QueryContext(ctx, `SELECT s.id,s.steps,
 sum(CASE WHEN json_extract(d.decision,'$.source')='center_event' AND json_extract(d.decision,'$.event_id')=e.id
  AND json_extract(d.decision,'$.version')=? AND json_extract(d.decision,'$.level') IN ('high','medium','low')
  AND (json_extract(d.decision,'$.reason')<>'validated_write_denied' OR
  (json_extract(d.decision,'$.outcome')='rejected_unchanged' AND json_extract(d.decision,'$.level')='high')) THEN 1 ELSE 0 END),
 max(CASE WHEN json_extract(d.decision,'$.source')='center_event' AND json_extract(d.decision,'$.event_id')=e.id
  AND json_extract(d.decision,'$.version')=? AND json_extract(d.decision,'$.level')='high'
  AND json_extract(d.decision,'$.reason')='validated_write_denied' AND json_extract(d.decision,'$.outcome')='rejected_unchanged' THEN 1 ELSE 0 END)
 FROM json_each(?) j CROSS JOIN sessions s ON s.id=j.key LEFT JOIN events e ON e.session_id=s.id
 LEFT JOIN event_risk d ON d.event_id=e.id GROUP BY s.id`, risk.Version, risk.Version, string(raw))
	if err != nil {
		s.storageError(w, err)
		return
	}
	defer rows.Close()
	complete := map[string]bool{}
	permissions := map[string]string{}
	for rows.Next() {
		var id string
		var total, decisions, denied int
		if err = rows.Scan(&id, &total, &decisions, &denied); err != nil {
			s.storageError(w, err)
			return
		}
		complete[id] = total > 0 && active[id] == total
		if denied > 0 {
			permissions[id] = "denied"
		} else if decisions != total {
			permissions[id] = "unknown"
		}
	}
	if err = rows.Err(); err != nil {
		s.storageError(w, err)
		return
	}
	report := v.replay(history, ids, complete, permissions)
	if limited {
		report.Limited = true
		for i := range report.Quality {
			report.Quality[i].PerThousand = nil
			report.Quality[i].RepeatRate = nil
		}
	}
	err = s.Store.Write(ctx, func(tx *sql.Tx) error {
		return s.Store.Audit(ctx, tx, "chain_validation", map[string]any{"cutoff": v.Cutoff, "holdout": v.Holdout, "normal": report.Normal, "confirmed": report.Confirmed, "excluded": report.Excluded, "rules": len(report.Quality)})
	})
	if err != nil {
		s.storageError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	api.JSON(w, 200, report)
}

type reviewedWindow struct {
	first     agentmark.Observation
	last      float64
	steps     int
	indicator bool
	scopes    []string
	eligible  bool
	test      bool
}

func (v learningValidation) replay(history []agentmark.Observation, ids map[string]int, complete map[string]bool, permissions map[string]string) validationReport {
	out := validationReport{Shifts: map[int]*shiftReview{}, Actors: map[string]*actorGroup{}, Quality: []ruleQuality{}, Baselines: []baselineResult{}}
	windows := make([]reviewedWindow, len(v.Tasks)+1)
	for _, e := range history {
		n := ids[e.Session]
		if n == 0 {
			continue
		}
		w := &windows[n]
		if w.steps == 0 {
			w.first = e
		}
		scope := e.Node + "/" + e.Protocol
		if !slices.Contains(w.scopes, scope) {
			w.scopes = append(w.scopes, scope)
		}
		w.steps++
		w.last = e.At
		w.indicator = w.indicator || automationIndicator(e.Signals)
	}
	held := map[string]bool{}
	dimension := func(x reviewedTask) string {
		if v.Holdout == "role" {
			return x.Role
		}
		if v.Holdout == "template" {
			return x.Template
		}
		return ""
	}
	for i, x := range v.Tasks {
		w := &windows[i+1]
		w.test = w.first.At >= float64(v.Cutoff)
		w.eligible = (w.test || w.last < float64(v.Cutoff)) && !slices.ContainsFunc(x.Sessions, func(id string) bool { return !complete[id] })
		if !w.eligible {
			out.Excluded++
			continue
		}
		if w.test {
			if key := dimension(x); key != "" {
				held[key] = true
			}
			if x.Outcome == "confirmed" {
				out.Confirmed++
			} else {
				out.Normal++
			}
		}
	}
	var train, test []agentmark.Observation
	byEvent := map[string]int{}
	for _, e := range history {
		n := ids[e.Session]
		if e.At >= float64(v.Cutoff) {
			test = append(test, e)
			if windows[n].eligible && windows[n].test {
				byEvent[e.ID] = n
			}
			continue
		}
		// A role/template split requires explicit labels on training examples.
		if n == 0 && (v.Holdout == "role" || v.Holdout == "template") {
			continue
		}
		if n != 0 && (!windows[n].eligible || v.Tasks[n-1].Outcome != "confirmed" || held[dimension(v.Tasks[n-1])]) {
			continue
		}
		train = append(train, e)
	}
	out.Training = len(train)
	study, hits := agentmark.Replay(train, test)
	out.Limited = study.Limited
	scores := map[string]map[int]int{}
	for _, p := range study.Patterns {
		scores[p.ID] = map[int]int{}
	}
	for _, hit := range hits {
		n := byEvent[hit.Events[0]]
		if n == 0 || slices.ContainsFunc(hit.Events, func(id string) bool { return byEvent[id] != n }) {
			continue
		}
		scores[hit.Pattern][n]++
	}
	flagged := map[int]bool{}
	for _, p := range study.Patterns {
		q := ruleQuality{Pattern: p.ID, ReviewBy: p.Validated + 30*86400}
		for n, count := range scores[p.ID] {
			x := v.Tasks[n-1]
			flagged[n] = true
			q.Hits++
			q.Repeats += count - 1
			q.Seconds += x.Seconds
			if x.Outcome != "confirmed" {
				q.False++
			} else if x.Prior == nil {
				q.PriorUnknown++
			} else if !*x.Prior {
				q.Additional++
			}
		}
		if q.Hits > 0 && !out.Limited {
			rate := float64(q.Repeats) / float64(q.Hits+q.Repeats)
			q.RepeatRate = &rate
		}
		if out.Normal > 0 && !out.Limited {
			rate := float64(q.False) * 1000 / float64(out.Normal)
			q.PerThousand = &rate
		}
		out.Quality = append(out.Quality, q)
	}
	for i, x := range v.Tasks {
		w := windows[i+1]
		if !w.eligible || !w.test {
			continue
		}
		group := out.Actors[x.Actor]
		if group == nil {
			group = &actorGroup{}
			out.Actors[x.Actor] = group
		}
		group.Tasks++
		if slices.ContainsFunc(x.Sessions, func(id string) bool { return permissions[id] == "denied" }) {
			group.Denied++
		} else if slices.ContainsFunc(x.Sessions, func(id string) bool { return permissions[id] == "unknown" }) {
			group.Unknown++
		}
		if w.indicator || flagged[i+1] {
			group.Indicators++
		} else {
			group.Abstained++
		}
		if flagged[i+1] && x.Outcome != "confirmed" {
			group.NormalHits++
		}
		b := v.baseline(i+1, windows)
		s := out.Shifts[b.Shift]
		if s == nil {
			s = &shiftReview{}
			out.Shifts[b.Shift] = s
		}
		if x.Outcome == "confirmed" {
			s.AllConfirmed++
		}
		if b.Status == "flagged" || b.Status == "within" {
			s.Scored++
			if x.Outcome == "confirmed" {
				s.Confirmed++
				out.Known++
			}
			if b.Status == "flagged" {
				s.Flagged++
				if x.Prior == nil {
					s.Unknown++
				} else if !*x.Prior {
					s.Additional++
				}
				if x.Outcome == "confirmed" {
					s.Found++
					out.Detected++
				}
			}
		} else {
			s.Abstained++
		}

		out.Baselines = append(out.Baselines, b)
	}
	return out
}

// Assign overnight work to the day the shift began, in the site's local time.
func (v learningValidation) shiftAt(at float64) time.Time {
	hours := v.Shifts
	if len(hours) == 0 {
		hours = []int{0, 8, 16}
	}
	when := time.Unix(int64(at)+int64(v.Offset)*60, 0).UTC()
	start := hours[len(hours)-1]
	for _, h := range hours {
		if h > when.Hour() {
			break
		}
		start = h
	}
	if start > when.Hour() {
		when = when.AddDate(0, 0, -1)
	}
	return time.Date(when.Year(), when.Month(), when.Day(), start, 0, 0, 0, time.UTC)
}

func (v learningValidation) baseline(n int, windows []reviewedWindow) baselineResult {
	t, w := v.Tasks[n-1], windows[n]
	stamp := v.shiftAt(w.first.At)
	b := baselineResult{Task: n, Status: "new_node", Steps: w.steps, Shift: stamp.Hour(), LocalDay: stamp.Format(time.DateOnly)}
	switch {
	case t.Cycle == "outage" || t.Cycle == "release":
		b.Status = t.Cycle
		return b
	case w.last > 0 && !v.shiftAt(w.last).Equal(stamp):
		b.Status = "cross_shift"
		return b
	}
	// Match normal tasks on the same route, not just the entry protocol.
	// Count each historic shift once, even when one day contains many retries.
	byDay := map[string][]int{}
	var days []string
	for i, x := range v.Tasks {
		other := windows[i+1]
		if !other.eligible || other.test || x.Outcome == "confirmed" || other.first.Node != w.first.Node {
			continue
		}
		if b.Status == "new_node" {
			b.Status = "new_version"
		}
		if x.Version != t.Version || x.Template != t.Template {
			continue
		}
		b.Status = "low_sample"
		if other.first.Protocol != w.first.Protocol || !slices.Equal(w.scopes, other.scopes) || t.Role != x.Role || x.Cycle == "outage" || x.Cycle == "release" || (x.Cycle == "holiday") != (t.Cycle == "holiday") {
			continue
		}
		when := v.shiftAt(other.first.At)
		if !when.Before(stamp) || when.Hour() != stamp.Hour() || when.Weekday() != stamp.Weekday() || (other.last > 0 && !v.shiftAt(other.last).Equal(when)) {
			continue
		}
		key := when.Format(time.DateOnly)
		if len(byDay[key]) == 0 {
			days = append(days, key)
		}
		byDay[key] = append(byDay[key], i+1)
	}
	slices.Sort(days)
	median := func(values []int) int {
		slices.Sort(values)
		return (values[len(values)/2] + values[(len(values)-1)/2] + 1) / 2
	}
	var sizes []int
	for _, day := range days[max(0, len(days)-8):] {
		tasks := byDay[day]
		var values []int
		for _, id := range tasks {
			values = append(values, windows[id].steps)
		}
		m := median(values)
		b.References = append(b.References, tasks...)
		b.History = append(b.History, historicalShift{Day: day, Median: m, Tasks: tasks})
		sizes = append(sizes, m)
	}
	if len(sizes) < 3 {
		if t.Cycle == "holiday" && b.Status == "low_sample" {
			b.Status = "holiday"
		}
		return b
	}
	b.Median = median(sizes)
	for i, x := range sizes {
		sizes[i] = int(math.Abs(float64(x - b.Median)))
	}
	b.Threshold = b.Median + max(1, 3*median(sizes))
	b.Status = "within"
	if b.Steps > b.Threshold {
		b.Status = "flagged"
	}
	return b
}
