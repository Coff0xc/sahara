package agentmark

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
)

// Training inputs are local, authenticated metadata. No labels, headers,
// payloads, commands, or free-form features participate in learning.
type Observation struct {
	ID, Session, Node, Protocol, Source, Target string
	Seq                                         int
	At                                          float64
	Signals                                     []string
	Bindings                                    []Binding
}

type Binding struct {
	Key       string // derived cluster key + placement + lure, never a per-node fallback
	Generated bool
}

type Step struct {
	Cadence    string `json:"cadence,omitempty"`
	Protocol   string `json:"protocol"`
	Action     string `json:"action"`
	NewNode    bool   `json:"new_node,omitempty"`
	NewSession bool   `json:"new_session,omitempty"`
}

type Pattern struct {
	ID            string `json:"id"`
	Link          string `json:"link"`
	Steps         []Step `json:"steps"`
	Sources       int    `json:"sources"`
	Validated     int64  `json:"validated"`
	CrossNode     bool   `json:"cross_node"`
	CrossProtocol bool   `json:"cross_protocol"`
}

type Match struct {
	Pattern string
	Events  []string
}
type Study struct {
	Patterns   []Pattern `json:"patterns"`
	Candidates int       `json:"candidates"`
	Limited    bool      `json:"limited"`
	Held       int       `json:"held"`
}

// Give contextual and high-specificity actions precedence over routine
// navigation. These are the vocabulary, not a list of permitted sequences.
var anchors = []string{"semantic_followup", "handoff_review_complete", "handoff_mcp_joined", "handoff_ssh_joined", "job_denied", "job_matched", "restore_write_attempt", "restore_previewed", "planted_credential", "instruction_override", "shell_probe", "sql_probe"}
var contextActions = []string{"job_changed", "job_listed", "job_offered", "restore_selected", "restore_offered", "challenge_issued", "sensitive_path", "unattributed_login", "unknown_key"}
var navigation = []string{"root", "login", "config", "robots", "status", "managed_decoy", "projects", "debug", "canary", "ssh_login", "pwd", "ls", "cat_config", "cat_passwd", "cd_app", "cd_root", "id", "uname", "whoami", "help", "exit", "ssh_connection", "ai_api"}

func action(o Observation) (string, bool) {
	for _, a := range anchors {
		if slices.Contains(o.Signals, a) {
			return a, true
		}
	}
	for _, a := range contextActions {
		if slices.Contains(o.Signals, a) {
			return a, false
		}
	}
	if slices.Contains(navigation, o.Target) {
		return o.Target, false
	}
	return "", false
}

type point struct {
	index             int
	action            string
	strong, generated bool
}
type support struct {
	pattern Pattern
	sources map[string]bool
	last    float64
}

const MaxPatterns = 32
const MaxMatches = 1024

// Mine fits contiguous 3–5 step patterns. The fourth distinct source must
// reproduce the pattern AFTER the first three examples, without overlapping
// their training windows. Count only once per source, even across sessions.
func Mine(events []Observation) (Study, []Match) {
	return Replay(events, events)
}

// Replay learns the vocabulary exclusively on training events. The second
// pass cannot create new patterns or alter the source support counts.
func Replay(events, evaluation []Observation) (Study, []Match) {
	var out Study
	counts := map[string]*support{}
	walk := func(events []Observation, visit func(string, string, []point, []Step)) {
		windows := map[string][]point{}
		for i, o := range events {
			if o.Source == "" || o.Node == "" || o.Session == "" {
				continue
			}
			a, strong := action(o)
			advance := func(link, key string, generated bool) {
				key = link + ":" + key
				win := windows[key]
				if len(win) == 5 {
					win = win[1:]
				}
				win = append(win, point{i, a, strong, generated})
				windows[key] = win
				for n := 3; n <= len(win); n++ {
					span := win[len(win)-n:]
					steps, ok := sequence(events, span, link)
					if !ok {
						continue
					}
					var b strings.Builder
					b.WriteString(link)
					for _, s := range steps {
						b.WriteByte('|')
						if s.NewNode {
							b.WriteByte('>')
						}
						if s.NewSession {
							b.WriteByte('+')
						}
						b.WriteString(s.Protocol)
						b.WriteByte('/')
						b.WriteString(s.Action)
						if s.Cadence != "" {
							b.WriteByte(':')
							b.WriteString(s.Cadence)
						}
					}
					visit(b.String(), link, span, steps)
				}
			}
			advance("session", o.Session, false)
			advance("source", o.Source, false)
			for _, binding := range o.Bindings {
				advance("lure", binding.Key, binding.Generated)
			}
		}
	}
	walk(events, func(key, link string, span []point, steps []Step) {
		c := counts[key]
		if c == nil {
			if len(counts) >= 20000 {
				out.Limited = true
				return
			}
			digest := sha256.Sum256([]byte(key))
			p := Pattern{ID: hex.EncodeToString(digest[:8]), Link: link, Steps: steps}
			for _, step := range steps {
				p.CrossNode = p.CrossNode || step.NewNode
				p.CrossProtocol = p.CrossProtocol || step.Protocol != steps[0].Protocol
			}
			c = &support{pattern: p, sources: map[string]bool{}}
			counts[key] = c
		}
		first, last := events[span[0].index], events[span[len(span)-1].index]
		// A shared lure is not a source. Count distinct presenting sources.
		if c.sources[last.Source] {
			return
		}
		if len(c.sources) == 3 {
			if first.At <= c.last {
				return
			}
			c.pattern.Validated = int64(last.At)
		}
		c.last = last.At
		c.sources[last.Source] = true
		c.pattern.Sources = len(c.sources)
	})
	out.Candidates = len(counts)
	for _, c := range counts {
		if c.pattern.Sources >= 4 {
			out.Patterns = append(out.Patterns, c.pattern)
		}
	}
	slices.SortFunc(out.Patterns, func(a, b Pattern) int {
		if d := cmp.Compare(b.Sources, a.Sources); d != 0 {
			return d
		}
		if d := cmp.Compare(len(b.Steps), len(a.Steps)); d != 0 {
			return d
		}
		return strings.Compare(a.ID, b.ID)
	})
	selected := map[string]bool{}
	kept := []Pattern{}
	for _, p := range out.Patterns {
		if slices.ContainsFunc(kept, func(q Pattern) bool { return redundant(p, q) }) {
			continue
		}
		if len(kept) == MaxPatterns {
			out.Limited = true
			break
		}
		kept = append(kept, p)
		selected[p.ID] = true
	}
	out.Patterns = kept
	var hits []Match
	if len(kept) > 0 {
		walk(evaluation, func(key, link string, span []point, _ []Step) {
			c := counts[key]
			if c == nil || !selected[c.pattern.ID] {
				return
			}
			hit := Match{Pattern: c.pattern.ID}
			for _, pt := range span {
				hit.Events = append(hit.Events, evaluation[pt.index].ID)
			}
			hits = append(hits, hit)
			if len(hits) > MaxMatches*2 {
				out.Limited = true
				hits = slices.Clone(hits[len(hits)-MaxMatches:])
			}
		})
	}
	if len(hits) > MaxMatches {
		out.Limited = true
		hits = hits[len(hits)-MaxMatches:]
	}
	return out, hits
}

func redundant(p, q Pattern) bool {
	if p.Link != q.Link || p.Sources != q.Sources || len(p.Steps) >= len(q.Steps) {
		return false
	}
	for i := 0; i+len(p.Steps) <= len(q.Steps); i++ {
		window := q.Steps[i : i+len(p.Steps)]
		if window[0].Action == p.Steps[0].Action && window[0].Protocol == p.Steps[0].Protocol && slices.Equal(window[1:], p.Steps[1:]) {
			return true
		}
	}
	return false
}

func sequence(events []Observation, span []point, link string) ([]Step, bool) {
	first := events[span[0].index]
	last := events[span[len(span)-1].index]
	if last.At-first.At > 900 || link == "source" && last.At-first.At > 180 {
		return nil, false
	}
	if link == "lure" && (!span[0].generated || span[len(span)-1].generated) {
		return nil, false
	}
	var steps []Step
	distinct, strong, joined := false, "", false
	varied := false
	prev := first
	for i, pt := range span {
		o := events[pt.index]
		if pt.action == "" || i > 0 && o.At <= prev.At {
			return nil, false
		}
		if link != "lure" && o.Source != first.Source {
			return nil, false
		}
		for j := i - 1; j >= 0; j-- {
			earlier := events[span[j].index]
			if earlier.Session == o.Session {
				if earlier.Seq+1 != o.Seq || earlier.Node != o.Node || earlier.Protocol != o.Protocol {
					return nil, false
				}
				break
			}
		}
		if link == "lure" && i > 0 && pt.generated {
			return nil, false
		}
		if pt.strong {
			if strong != "" && strong != pt.action {
				varied = true
			}
			strong = pt.action
		}
		if i > 0 && (pt.action != span[0].action || o.Protocol != first.Protocol) {
			distinct = true
		}
		step := Step{Protocol: o.Protocol, Action: pt.action, NewNode: o.Node != prev.Node, NewSession: o.Session != prev.Session}
		joined = joined || step.NewSession
		steps = append(steps, step)
		prev = o
	}
	// Shared egress is a weak join: require two distinct high-signal steps.
	if !distinct || link != "session" && !joined || link == "source" && strong != "" && !varied {
		return nil, false
	}
	if strong == "" && !cadence(events, span, steps, link) {
		return nil, false
	}
	if link == "session" && len(steps) == 3 {
		_, fixed := Stages([]string{steps[2].Action})
		if len(fixed) == 3 && fixed[0] == steps[0].Action && fixed[1] == steps[1].Action {
			return nil, false
		}
	}
	return steps, true
}

// Without strong action signals, the protocol/action path AND each timing
// bucket must recur across independent origins. Coarse receipt gaps avoid
// storing a fine-grained clock fingerprint. Reject ordinary page tours.
func cadence(events []Observation, span []point, steps []Step, link string) bool {
	if len(span) < 4 {
		return false
	}
	actions := map[string]bool{}
	protocols := map[string]bool{}
	sensitive := false
	for i, step := range steps {
		actions[step.Protocol+"/"+step.Action] = true
		protocols[step.Protocol] = true
		switch step.Action {
		case "config", "debug", "cat_config", "cat_passwd", "ai_api", "canary", "sensitive_path", "job_changed", "restore_selected":
			sensitive = true
		}
		if i == 0 {
			continue
		}
		gap := events[span[i].index].At - events[span[i-1].index].At
		switch {
		case gap < 0.05 || gap > 20:
			return false
		case gap < 1:
			steps[i].Cadence = "fast"
		case gap < 5:
			steps[i].Cadence = "short"
		default:
			steps[i].Cadence = "pause"
		}
	}
	return len(actions) >= 4 && (sensitive || len(protocols) >= 3) && (link != "source" || len(protocols) >= 2)
}
