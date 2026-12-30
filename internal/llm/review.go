package llm

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/agentmark"
)

type ReviewAdvisory struct {
	ID        string   `json:"id"`
	Published string   `json:"published"`
	Issuer    string   `json:"issuer"`
	Product   string   `json:"product"`
	Protocol  string   `json:"protocol"`
	Signals   []string `json:"signals"`
}

// UnmarshalJSON enforces exact field names even with a case-insensitive
// outer decoder. Time and signal constraints are checked by ValidateAdvisories.
func (a *ReviewAdvisory) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if !decodeAdvice(data, &fields, true) || len(fields) != 6 {
		return errors.New("invalid advisory fields")
	}
	for _, key := range []string{"id", "published", "issuer", "product", "protocol", "signals"} {
		if fields[key] == nil {
			return errors.New("invalid advisory field name")
		}
	}
	type wire ReviewAdvisory
	var decoded wire
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*a = ReviewAdvisory(decoded)
	return nil
}

type ReviewEvent struct {
	ID      string   `json:"id"`
	Created float64  `json:"created"`
	Signals []string `json:"signals"`
}

// DisclosureMatch records why the local rule matched, independently of the
// chosen ranking. The model receives no identifiers, timestamps or labels.
type DisclosureMatch struct {
	Event         string   `json:"event"`
	IssuerDigest  string   `json:"issuer_sha256"`
	ProductDigest string   `json:"product_sha256"`
	Revision      string   `json:"revision"`
	Protocol      string   `json:"protocol"`
	Applicability string   `json:"applicability"`
	Advisory      string   `json:"advisory"`
	Observed      float64  `json:"observed"`
	Published     string   `json:"published"`
	Signals       []string `json:"signals"`
}

type ActivityReview struct {
	Analysis  *ReviewAnalysis   `json:"analysis,omitempty"`
	Baseline  string            `json:"baseline,omitempty"`
	ElapsedMS int64             `json:"elapsed_ms"`
	Reserved  bool              `json:"reserved,omitempty"`
	CallID    string            `json:"model_call_id,omitempty"`
	Matches   []DisclosureMatch `json:"matches,omitempty"`
	Source    string            `json:"source"`
	Reason    string            `json:"reason"`
	Tasks     []string          `json:"tasks"`
	Before    []string          `json:"before"`
	After     []string          `json:"after"`
	Signals   []string          `json:"signals"`
}

var (
	advisoryID      = regexp.MustCompile(`^CVE-[0-9]{4}-[0-9]{4,19}$`)
	advisoryLabel   = regexp.MustCompile(`^[\pL\pN ._()+-]{1,72}$`)
	advisorySignals = []string{"sql_probe", "shell_probe", "instruction_override", "sensitive_path", "agent_trace", "scanner", "semantic_followup"}
	reviewFactKinds = []string{"observation", "event_coverage", "before_disclosure", "after_disclosure", "tool_marker", "scanner_marker", "context_reuse", "anomaly_marker"}
)

const publishedLayout = "2006-01-02T15:04:05Z"

// ValidateAdvisories allows an empty local feed. It never fetches metadata.
func ValidateAdvisories(feed []ReviewAdvisory, now time.Time) error {
	if len(feed) > 500 {
		return errors.New("too many advisories")
	}
	seen := make(map[string]bool, len(feed))
	for _, a := range feed {
		published, err := time.Parse(publishedLayout, a.Published)
		if err != nil || published.Format(publishedLayout) != a.Published || published.After(now) ||
			!advisoryID.MatchString(a.ID) || seen[a.ID] ||
			!advisoryLabel.MatchString(a.Issuer) || strings.TrimSpace(a.Issuer) == "" ||
			!advisoryLabel.MatchString(a.Product) || strings.TrimSpace(a.Product) == "" ||
			(a.Protocol != "http" && a.Protocol != "ssh" && a.Protocol != "mcp") ||
			len(a.Signals) < 2 || len(a.Signals) > 5 {
			return errors.New("invalid or duplicate review advisory")
		}
		seen[a.ID] = true
		marker := false
		for i, s := range a.Signals {
			if !slices.Contains(advisorySignals, s) || slices.Contains(a.Signals[:i], s) {
				return errors.New("invalid advisory signal")
			}
			marker = marker || slices.Contains(advisorySignals[:3], s)
		}
		if !marker {
			return errors.New("advisory needs a review marker")
		}
	}
	if raw, err := json.Marshal(feed); err != nil || len(raw) > 256<<10 {
		return errors.New("oversized advisory feed")
	}
	return nil
}

// Keep only fixed observation names. No event IDs, dates, protocol, advisory
// contents, or operator-supplied labels are included in the provider input.
func observedSignal(s string) bool {
	switch s {
	case "planted_credential", "unattributed_login", "unknown_key", "job_listed", "job_changed", "job_matched",
		"job_denied", "restore_write_attempt", "handoff_mcp_joined", "handoff_ssh_joined", "handoff_review_complete", "verified_handoff":
		return true
	}
	return agentmark.Behavior(s) || agentmark.Known(s) || slices.Contains(advisorySignals, s)
}

type retainedSample struct {
	id      string
	created float64
	signals map[string]bool
}

func (r *ActivityReview) compare(samples []retainedSample, protocol string, feed []ReviewAdvisory) {
	const limit = 32
	for _, a := range feed {
		if a.Protocol != protocol {
			continue
		}
		disclosure, _ := time.Parse(publishedLayout, a.Published) // already validated
		for _, sample := range samples {
			delta := sample.created - float64(disclosure.Unix())
			if math.Abs(delta) > 30*86400 || slices.ContainsFunc(a.Signals, func(s string) bool { return !sample.signals[s] }) {
				continue
			}
			bucket := &r.After
			if delta < 0 {
				bucket = &r.Before
			}
			if len(*bucket) < limit {
				*bucket = append(*bucket, a.ID)
				body, _ := json.Marshal(a)
				r.Matches = append(r.Matches, DisclosureMatch{Event: sample.id, IssuerDigest: fmt.Sprintf("%x", sha256.Sum256([]byte(a.Issuer))), ProductDigest: fmt.Sprintf("%x", sha256.Sum256([]byte(a.Product))), Protocol: a.Protocol, Revision: fmt.Sprintf("%x", sha256.Sum256(body)), Applicability: "unverified", Advisory: a.ID, Observed: sample.created, Published: a.Published, Signals: slices.Clone(a.Signals)})
			}
			break // First same-event overlap only, as in the session view.
		}
	}
}

func (r ActivityReview) options(has map[string]bool, retained, gap bool) AdviceInput {
	input := AdviceInput{Version: AdviceVersion, Purpose: "review"}
	fact := func(kind, state string) string {
		input.Facts = append(input.Facts, AdviceFact{ID: kind, Kind: kind, State: state})
		return kind
	}
	add := func(kind string, refs ...string) {
		input.Candidates = append(input.Candidates, AdviceCandidate{ID: kind, Kind: kind, Facts: refs})
	}
	var base string
	if gap || !retained {
		base = fact("event_coverage", "missing")
		add("check_event_gap", base)
	}
	if retained {
		base = fact("observation", "observed")
	}
	if len(r.Before) > 0 {
		add("review_before", fact("before_disclosure", "observed"))
	}
	if len(r.After) > 0 {
		add("review_after", fact("after_disclosure", "observed"))
	}
	var indicators []string
	if has["agent_trace"] || slices.ContainsFunc(r.Signals, agentmark.Known) || slices.ContainsFunc(r.Signals, agentmark.Behavior) {
		indicators = append(indicators, fact("tool_marker", "observed"))
	}
	if has["scanner"] {
		indicators = append(indicators, fact("scanner_marker", "observed"))
	}
	if len(indicators) > 0 {
		if slices.ContainsFunc(r.Signals, agentmark.Behavior) || has["semantic_followup"] || has["job_matched"] || has["handoff_mcp_joined"] || has["handoff_ssh_joined"] || has["handoff_review_complete"] || has["verified_handoff"] {
			indicators = append(indicators, fact("context_reuse", "observed"))
		}
		add("review_automation", indicators...)
	}
	if has["sql_probe"] || has["shell_probe"] || has["instruction_override"] || has["planted_credential"] || has["job_denied"] || has["restore_write_attempt"] {
		add("review_anomaly", fact("anomaly_marker", "observed"))
	}
	if retained {
		add("trace_origin", base)
	}
	add("review_alternative", base)
	return input
}

// ReviewActivity compares retained events in session order (UTC Unix seconds).
// Model interpretations are separate from the local findings and task allowlist.
func ReviewActivity(ctx context.Context, events []ReviewEvent, protocol string, feed []ReviewAdvisory, cfg AdviceConfig) (ActivityReview, error) {
	if err := ValidateAdvisories(feed, time.Now()); err != nil {
		return ActivityReview{}, err
	}
	result := ActivityReview{Before: []string{}, After: []string{}, Signals: []string{}}
	has := make(map[string]bool)
	seen := make(map[string]bool)
	var samples []retainedSample
	var window reviewWindow
	gap := false
	for _, e := range events {
		if strings.TrimSpace(e.ID) == "" || seen[e.ID] || e.Created <= 0 || math.IsNaN(e.Created) || math.IsInf(e.Created, 0) {
			gap = true
			continue
		}
		seen[e.ID] = true
		if cfg.Endpoint != "" {
			window.append(e)
		}
		sample := retainedSample{e.ID, e.Created, make(map[string]bool)}
		for _, s := range e.Signals {
			if !observedSignal(s) {
				continue
			}
			sample.signals[s] = true
			if !has[s] {
				result.Signals = append(result.Signals, s)
				has[s] = true
			}
		}
		if len(sample.signals) >= 2 {
			samples = append(samples, sample)
		}
	}
	slices.Sort(result.Signals)
	result.compare(samples, protocol, feed)
	input := result.options(has, len(seen) > 0, gap)
	result.Baseline = input.Candidates[0].Kind
	ranking, err := advise(ctx, input, cfg, window)
	if err != nil {
		// A rejected endpoint must never prevent local review.
		ranking, err = Advise(ctx, input, AdviceConfig{})
		if err != nil {
			return ActivityReview{}, err
		}
		ranking.Reason = "invalid_config"
	}
	result.Source, result.Reason = ranking.Source, ranking.Reason
	result.Analysis = ranking.Analysis
	result.Reserved, result.CallID = ranking.Reserved, ranking.CallID
	for _, task := range ranking.Ranked {
		result.Tasks = append(result.Tasks, task.Kind)
	}
	return result, nil
}
