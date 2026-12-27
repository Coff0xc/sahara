package lureproto

import (
	"encoding/json"
	"fmt"
	"slices"
)

const (
	statusSchemaV2  = "sahara.status.v2"
	maxStatusPhases = 8
	sampleStatusV2  = `{
  "schema": "sahara.status.v2",
  "service": "print-queue",
  "version": "2.0.0",
  "components": [
    {"name":"renderer","state":"ready","jobs":2,"capacity":12},
    {"name":"scheduler","state":"ready","jobs":0,"capacity":6}
  ],
  "timeline": [
    {"changes":[{"name":"renderer","state":"degraded","jobs":11}]},
    {"changes":[{"name":"scheduler","state":"maintenance","jobs":1},{"name":"renderer","state":"ready","jobs":3}]},
    {"changes":[{"name":"scheduler","state":"ready","jobs":0},{"name":"renderer","state":"ready","jobs":0}]}
  ]
}`
)

var statusStates = []string{"ready", "maintenance", "degraded", "offline"}

func SampleStatusTemplateV2() string { return sampleStatusV2 }

type statusStep struct {
	Changes []statusReading `json:"changes"`
}

type statusReading struct {
	Name  string `json:"name"`
	State string `json:"state"`
	Jobs  int    `json:"jobs"`
}

type statusView struct {
	components []statusComponent
	state      string
}

// Materialize all states before binding a socket. A step can replace only
// the state and load of existing components. It cannot alter capabilities,
// identifiers or capacities. No runtime evaluation of the supplied document.
func (t *statusTemplate) compileTimeline(steps []json.RawMessage, worst int) bool {
	if len(steps) < 1 || len(steps) >= maxStatusPhases || len(t.Timeline) != len(steps) {
		return false
	}
	names := make(map[string]int, len(t.Components))
	for i, c := range t.Components {
		names[c.Name] = i
	}
	current := t.Components
	for i, step := range t.Timeline {
		var raw struct {
			Changes []json.RawMessage `json:"changes"`
		}
		if !exactStatusFields(steps[i], "changes") || len(step.Changes) == 0 || len(step.Changes) > len(names) || json.Unmarshal(steps[i], &raw) != nil || len(raw.Changes) != len(step.Changes) {
			return false
		}
		next := slices.Clone(current)
		seen := map[string]bool{}
		for j, change := range step.Changes {
			index, ok := names[change.Name]
			if !ok || seen[change.Name] || !exactStatusFields(raw.Changes[j], "name", "state", "jobs") ||
				!slices.Contains(statusStates, change.State) || change.Jobs < 0 || change.Jobs > next[index].Capacity ||
				(change.Jobs == current[index].Jobs && change.State == current[index].State) {
				return false
			}
			seen[change.Name] = true
			next[index].State, next[index].Jobs = change.State, change.Jobs
		}
		rank := 0
		for _, c := range next {
			rank = max(rank, slices.Index(statusStates, c.State))
		}
		worst = max(worst, rank)
		t.views = append(t.views, statusView{components: next, state: statusStates[rank]})
		current = next
	}
	t.summary.Phases = len(t.views)
	t.summary.WorstState = statusStates[worst]
	return true
}

// The only per-connection state is an index in an immutable, finite sequence.
// Both end stops are stable. Navigation cannot change another connection.
type statusCursor struct {
	page     *statusTemplate
	position int
}

func (v *statusCursor) browse(c *session, cmd string) string {
	target := v.position
	switch cmd {
	case "next":
		target++
	case "prev":
		target--
	}
	if target < 0 || target >= len(v.page.views) {
		c.count(func(p *ProtocolStats) { p.Boundary++; p.Refused++ })
		return "409 Phase boundary.\r\n"
	}
	v.position = target
	c.count(func(p *ProtocolStats) {
		switch cmd {
		case "next":
			p.Next++
		case "prev":
			p.Prev++
		case "phase":
			p.Phase++
		}
	})
	return fmt.Sprintf("200 schema=%s phase=%d/%d state=%s\r\n", statusSchemaV2, v.position+1, len(v.page.views), v.page.views[v.position].state)
}
