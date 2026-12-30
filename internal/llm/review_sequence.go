package llm

import (
	"slices"
	"strconv"
	"strings"

	"github.com/Coff0xc/sahara/internal/agentmark"
)

// References are minted here, never copied from the event. Only the coarse
// intervals and fixed categories are serialized into the provider request.
type reviewWindow []reviewObservation
type reviewObservation struct {
	Gap     string   `json:"gap"`
	Link    string   `json:"link,omitempty"`
	Refs    []string `json:"refs"`
	id      string
	created float64
	signals []string
}

func reviewGap(seconds float64) string {
	switch {
	case seconds < 0:
		return "reversed"
	case seconds == 0:
		return "tied"
	case seconds < 2:
		return "under2s"
	case seconds < 60:
		return "under1m"
	case seconds < 300:
		return "under5m"
	default:
		return "long"
	}
}

func reviewCue(signal string) string {
	switch signal {
	case "scanner":
		return "scan"
	case "sql_probe", "shell_probe", "instruction_override":
		return "anomaly"
	case "sensitive_path":
		return "sensitive"
	case "agent_trace":
		return "tool"
	case "planted_credential", "unattributed_login", "unknown_key":
		return "access"
	case "job_listed", "restore_offered":
		return "listing"
	case "job_changed", "job_revised":
		return "revision"
	case "job_matched", "semantic_followup", "restore_previewed":
		return "followup"
	case "handoff_mcp_joined", "handoff_ssh_joined", "handoff_review_complete", "verified_handoff":
		return "handoff"
	case "job_denied":
		return "denial"
	case "restore_write_attempt":
		return "write"
	}
	if agentmark.Behavior(signal) {
		return "sequence"
	}
	if agentmark.Known(signal) {
		return "tool"
	}
	return ""
}

func (w *reviewWindow) append(e ReviewEvent) {
	n := len(*w)
	if n >= 64 {
		return
	}
	row := reviewObservation{id: e.ID, created: e.Created, signals: e.Signals, Gap: "start"}
	if n > 0 {
		row.Gap = reviewGap(e.Created - (*w)[n-1].created)
	}
	prefix := strconv.Itoa(n) + ":"
	for _, s := range e.Signals {
		if s == "verified_handoff" {
			row.Link = "verified"
		}
		if cue := reviewCue(s); cue != "" && !slices.Contains(row.Refs, prefix+cue) {
			row.Refs = append(row.Refs, prefix+cue)
		}
	}
	if len(row.Refs) == 0 {
		row.Refs = []string{prefix + "other"}
	}
	slices.Sort(row.Refs)
	*w = append(*w, row)
}

// ReviewAnalysis is advisory. None of its fields select an executable task.
// Each interpretation has its own evidence, independent of the ranked order.
type ReviewAnalysis struct {
	Primary     ReviewArgument `json:"primary"`
	Alternative ReviewArgument `json:"alternative"`
	Limit       string         `json:"limit"`
	Next        string         `json:"next"`
	At          int            `json:"at"`
}
type ReviewArgument struct {
	Idea     string           `json:"idea"`
	Evidence []ReviewCitation `json:"evidence"`
}
type ReviewCitation struct {
	Index   int      `json:"index"`
	Event   string   `json:"event"`
	Cue     string   `json:"cue"`
	Gap     string   `json:"gap"`
	Signals []string `json:"signals,omitempty"`
}

const reviewInstruction = `Examine a sampled session in recorded order. Each gap is from the previous row (long >=5 minutes, reversed means clock regression). other means no shared marker. A handoff cue is a cross-protocol marker. Only link=verified confirms a local association. Missing rows are possible. Compare the timing and evolution of cues. Construct the most informative evidence path and a distinct plausible competing interpretation. Choose a check to distinguish them. Never infer identity, success or causality.
Return only one compact JSON object with these keys:
order: all option indexes exactly once, most relevant first (zero based).
idea, alternative: two different hypotheses from repeat (same non-other cue recurs), shift (two different non-other cues), reuse (later followup, sequence or handoff), boundary (denial or write), cadence (adjacent under2s), separate (long break), routine (possible expected activity), unclear (insufficient context).
path, contrast: arrays supporting idea and alternative respectively. Copy exact ref strings from sequence, one per cited row, strictly increasing, up to 5 per array. Use >=2 rows in path when available and >=1 in contrast. For cadence or separate cite adjacent rows spanning that gap.
limit: intent, identity, outcome, coverage (missing event_coverage), or clock (tied or reversed time in a path).
next: compare_sessions, check_schedule, inspect_decision (denial or write), check_history (revision, followup, sequence or handoff), check_clock (clock), or check_retention (coverage).
at: copy one ref from either path relevant to next (for check_clock cite the end of a tied or reversed interval).
For just one row, cite its actual ref in both arrays. For a single ordinary observation, use unclear and routine, limit intent and compare_sessions. Never invent another row.
No prose, commands, tools, extra keys or bare order arrays.`

func (w reviewWindow) argument(idea string, refs []string) (ReviewArgument, bool) {
	argument := ReviewArgument{Idea: idea}
	if len(refs) < 1 || len(refs) > 5 {
		return argument, false
	}
	valid := idea == "routine" || idea == "unclear"
	previous := -1
	var markers []string
	for _, ref := range refs {
		prefix, cue, _ := strings.Cut(ref, ":")
		i, err := strconv.Atoi(prefix)
		if err != nil || i <= previous || i >= len(w) || !slices.Contains(w[i].Refs, ref) {
			return argument, false
		}
		gap := "start"
		if previous >= 0 {
			gap = reviewGap(w[i].created - w[previous].created)
			for _, item := range w[previous+1 : i+1] {
				if item.Gap == "reversed" {
					gap = "reversed"
					break
				}
			}
		}
		citation := ReviewCitation{Index: i, Event: w[i].id, Cue: cue, Gap: gap}
		for _, signal := range w[i].signals {
			if reviewCue(signal) == cue && !slices.Contains(citation.Signals, signal) {
				citation.Signals = append(citation.Signals, signal)
			}
		}
		argument.Evidence = append(argument.Evidence, citation)
		switch idea {
		case "repeat":
			valid = valid || slices.Contains(markers, cue)
		case "shift":
			valid = valid || cue != "other" && len(markers) > 0 && markers[0] != cue
		case "reuse":
			valid = valid || previous >= 0 && (cue == "followup" || cue == "sequence" || cue == "handoff")
		case "boundary":
			valid = valid || cue == "denial" || cue == "write"
		case "cadence":
			valid = valid || i == previous+1 && gap == "under2s"
		case "separate":
			valid = valid || i == previous+1 && gap == "long"
		}
		if cue != "other" {
			markers = append(markers, cue)
		}
		previous = i
	}
	return argument, valid
}

func (w reviewWindow) interpret(content []byte, missing bool) ([]*int, *ReviewAnalysis) {
	var reply struct {
		Order                              []*int
		Idea, Alternative, Limit, Next, At string
		Path, Contrast                     []string
	}
	if _, ok := providerObject(content, "order", "idea", "alternative", "path", "contrast", "limit", "next", "at"); !ok ||
		!decodeAdvice(content, &reply, true) || reply.Idea == reply.Alternative || len(reply.Path) < min(len(w), 2) {
		return nil, nil
	}
	primary, ok := w.argument(reply.Idea, reply.Path)
	if !ok {
		return nil, nil
	}
	alternative, ok := w.argument(reply.Alternative, reply.Contrast)
	if !ok || !(slices.Contains(reply.Path, reply.At) || slices.Contains(reply.Contrast, reply.At)) {
		return nil, nil
	}
	prefix, cue, _ := strings.Cut(reply.At, ":")
	at, _ := strconv.Atoi(prefix) // membership in a verified path establishes the index
	clock := func(c ReviewCitation) bool {
		// A path can span an earlier reversal. A clock check must point
		// to the row where the recorded time actually tied or regressed.
		if reply.Next == "check_clock" && (c.Index != at || c.Cue != cue || w[at].Gap != "tied" && w[at].Gap != "reversed") {
			return false
		}
		return c.Gap == "tied" || c.Gap == "reversed"
	}
	switch reply.Limit {
	case "intent", "identity", "outcome":
	case "clock":
		if !slices.ContainsFunc(primary.Evidence, clock) && !slices.ContainsFunc(alternative.Evidence, clock) {
			return nil, nil
		}
	case "coverage":
		if !missing {
			return nil, nil
		}
	default:
		return nil, nil
	}
	switch reply.Next {
	case "check_schedule", "compare_sessions":
	case "inspect_decision":
		if cue != "denial" && cue != "write" {
			return nil, nil
		}
	case "check_history":
		if cue != "revision" && cue != "followup" && cue != "sequence" && cue != "handoff" {
			return nil, nil
		}
	case "check_clock":
		if reply.Limit != "clock" {
			return nil, nil
		}
	case "check_retention":
		if reply.Limit != "coverage" {
			return nil, nil
		}
	default:
		return nil, nil
	}
	return reply.Order, &ReviewAnalysis{primary, alternative, reply.Limit, reply.Next, at}
}
