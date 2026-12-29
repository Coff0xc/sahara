package defensereview

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/defenselab"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

// Replay begins at the last verified read on the path to the chosen denial.
// The full connected evidence is still checked for gaps and inconsistencies.
func denialStart(bundle casework.Bundle, denial string) string {
	i, _, err := startInvestigation(bundle, denial)
	if err != nil {
		return denial
	}
	i.trace()
	var best casework.Fact
	for _, fact := range i.facts {
		if defenselab.IsControlRead(fact) && i.precedes(fact, i.anchor) &&
			cmp.Or(cmp.Compare(fact.Received, best.Received), cmp.Compare(fact.Session, best.Session), cmp.Compare(fact.Sequence, best.Sequence), cmp.Compare(fact.ID, best.ID)) > 0 {
			best = fact
		}
	}
	if best.ID != "" {
		return best.ID
	}
	return denial
}

type SuggestedPair struct {
	Control
	Normal  string `json:"normal_task"`
	Counter string `json:"counterexample"`
}

type Analysis struct {
	Revision      int                      `json:"revision"`
	SourceCurrent bool                     `json:"source_current"`
	Elapsed       *int64                   `json:"case_to_replay_ms"`
	Suggestions   []SuggestedPair          `json:"suggestions,omitempty"`
	Policies      []defenselab.Explanation `json:"policies,omitempty"`
	Observations  []WindowResult           `json:"observations,omitempty"`
}

// Prefer a matching asset and actor kind, then a matching operation. Return
// the catalog task IDs, never a claim about unobserved real-world behavior.
func (r Regression) nearest(id, class string) string {
	op := r.History.SignedCase.Operations[id]
	kind := "service"
	if op.Protocol == "ssh" {
		kind = "terminal"
	}
	best, task := -1, ""
	for _, candidate := range r.Catalog.Input.Operations {
		if candidate.Class != class {
			continue
		}
		score := 0
		if strings.TrimSuffix(candidate.Object, "-approval") == op.Asset {
			score += 4
		}
		if candidate.Action == op.Action {
			score += 2
		}
		for _, p := range r.Catalog.Input.Principals {
			if p.ID == candidate.Principal && p.Kind == kind {
				score++
				break
			}
		}
		if score > best {
			best, task = score, candidate.Task
		}
	}
	return task
}

func (r Regression) Analyze(created int64, current bool) Analysis {
	a := Analysis{Revision: r.Revision, SourceCurrent: current}
	for _, e := range r.Events {
		if e.Action == "run" && a.Elapsed == nil && e.At >= created {
			elapsed := e.At - created
			a.Elapsed = &elapsed
		}
		if e.Field != nil && e.Run > 0 {
			a.Observations = append(a.Observations, r.fieldComparison(e))
		}
	}
	if r.Controls == nil || r.Catalog == nil {
		return a
	}
	if current && r.Status != "rejected" {
		for _, pair := range r.Plan.Steps[len(r.Plan.Steps)-1].Controls {
			if r.Denial != "" && r.Denial != pair.Denied {
				continue
			}
			a.Suggestions = append(a.Suggestions, SuggestedPair{pair, r.nearest(pair.Read, "normal"), r.nearest(pair.Denied, "forbidden")})
		}
	}
	if r.Runs > 0 && r.Verdict != "unknown" {
		branches := r.Details[r.Runs-1].Branches
		for _, b := range branches[1:] {
			a.Policies = append(a.Policies, defenselab.Explain(r.Catalog.Input, b.Policy, branches[0].Receipts, b.Receipts))
		}
	}
	return a
}

// MatchedWindow links an aggregate prior control to the same normal task
// on the same application version. Authorization and source records stay off site.
type MatchedWindow struct {
	Authorization     string `json:"authorization_sha256"`
	Evidence          string `json:"control_sha256"`
	Task              string `json:"task"`
	ControlTask       string `json:"control_task"`
	Version           string `json:"version"`
	ControlVersion    string `json:"control_version"`
	From              int64  `json:"from_unix_ms"`
	Until             int64  `json:"until_unix_ms"`
	Planned           int    `json:"planned"`
	Failed            *int   `json:"failed"`
	Unknown           *int   `json:"unknown"`
	ConcurrentChanges *int   `json:"concurrent_changes"`
}

func (m MatchedWindow) valid(f *FieldObservation) bool {
	return trialprotocol.ValidSHA256(m.Authorization) && trialprotocol.ValidSHA256(m.Evidence) && m.Evidence != f.EvidenceSHA256 &&
		trialprotocol.SafeToken(m.Task, 96) && trialprotocol.SafeToken(m.ControlTask, 96) && trialprotocol.SafeToken(m.Version, 96) && trialprotocol.SafeToken(m.ControlVersion, 96) &&
		m.From > 0 && m.Until > m.From && m.Until <= f.From && m.Planned > 0 && m.Planned <= 10000000 &&
		m.Failed != nil && m.Unknown != nil && *m.Failed >= 0 && *m.Failed <= m.Planned && *m.Unknown >= 0 && *m.Unknown <= m.Planned-*m.Failed &&
		m.ConcurrentChanges != nil && *m.ConcurrentChanges >= 0 && *m.ConcurrentChanges <= 10000000
}

type WindowResult struct {
	ReviewMinutes     *int     `json:"extra_review_minutes"`
	ConcurrentChanges *int     `json:"concurrent_changes"`
	ReleaseID         string   `json:"release_id"`
	Reason            string   `json:"reason"`
	Coverage          float64  `json:"coverage"`
	Loss              *float64 `json:"observed_loss"`
	Predicted         *float64 `json:"predicted_change"`
	Delta             *float64 `json:"observed_change"`
	Error             *float64 `json:"prediction_error"`
}

func (r Regression) fieldComparison(e Decision) WindowResult {
	f := e.Field
	m := f.Window
	n := f.Planned - f.Unknown
	out := WindowResult{ReleaseID: f.ReleaseID, Coverage: float64(n) / float64(f.Planned)}
	out.ReviewMinutes = f.ExtraReviewMinutes
	var release int64
	if m != nil {
		out.ConcurrentChanges = m.ConcurrentChanges
		for _, d := range r.Events {
			if d.Action == "release" && d.ReleaseID == f.ReleaseID {
				release = d.At
				break
			}
		}
	}
	if n > 0 {
		loss := float64(f.Failed) / float64(n)
		out.Loss = &loss
	}
	switch {
	case m == nil:
		out.Reason = "no_control"
	case m.Until > release:
		out.Reason = "post_release_control"
	case m.Task != m.ControlTask || m.Version != m.ControlVersion:
		out.Reason = "scope_mismatch"
	case *m.ConcurrentChanges > 0:
		out.Reason = "concurrent_changes"
	case f.Until-f.From != m.Until-m.From || (f.From-m.From)%(7*24*time.Hour).Milliseconds() != 0:
		out.Reason = "period_mismatch"
	case n == 0 || m.Planned == *m.Unknown || math.Abs(out.Coverage-float64(m.Planned-*m.Unknown)/float64(m.Planned)) > 0.05+1e-12:
		out.Reason = "coverage_mismatch"
	default:
		out.Reason = "task_unavailable"
		branches := r.Details[e.Run-1].Branches
		i := slices.IndexFunc(branches, func(s Score) bool { return s.Policy == r.Candidate })
		if i < 0 {
			return out
		}
		found := false
		original, candidate := true, true
		for j, op := range r.Catalog.Input.Operations {
			if op.Class != "normal" || op.Task != m.Task {
				continue
			}
			found = true
			original = original && branches[0].Receipts[j].Outcome == "allowed"
			candidate = candidate && branches[i].Receipts[j].Outcome == "allowed"
		}
		if found {
			prediction := 0.0
			if original && !candidate {
				prediction = 1
			}
			if !original && candidate {
				prediction = -1
			}
			delta := *out.Loss - float64(*m.Failed)/float64(m.Planned-*m.Unknown)
			gap := delta - prediction
			out.Reason, out.Predicted, out.Delta, out.Error = "comparable", &prediction, &delta, &gap
		}
	}
	return out
}

type BuildEntry struct {
	ID       string `json:"id"`
	Input    string `json:"input_sha256"`
	Expected string `json:"expected_sha256,omitempty"`
}

type BuildPlan struct {
	Entries    []BuildEntry `json:"entries"`
	MaxChanged int          `json:"max_changed"`
}

func (p BuildPlan) Valid() bool {
	if len(p.Entries) < 1 || len(p.Entries) > 50 || p.MaxChanged < 0 || p.MaxChanged > len(p.Entries) {
		return false
	}
	seen := map[string]bool{}
	for _, e := range p.Entries {
		if !casework.ValidID(e.ID) || !trialprotocol.ValidSHA256(e.Input) || seen[e.ID] || (e.Expected != "" && !trialprotocol.ValidSHA256(e.Expected)) {
			return false
		}
		seen[e.ID] = true
	}
	return true
}

func (e BuildEntry) Matches(r Regression) bool {
	return r.ID == e.ID && r.InputSHA == e.Input && (e.Expected == "" || r.Runs > 0 && r.Runs == len(r.Details) && r.Details[r.Runs-1].SHA == e.Expected)
}

type BuildCheck struct {
	ID       string                 `json:"id"`
	Status   string                 `json:"status"`
	Input    string                 `json:"input_sha256,omitempty"`
	Rules    string                 `json:"rules_version,omitempty"`
	Catalog  string                 `json:"catalog_version,omitempty"`
	Expected string                 `json:"expected_sha256,omitempty"`
	Actual   string                 `json:"actual_sha256,omitempty"`
	First    *defenselab.Difference `json:"first_difference,omitempty"`
	Source   string                 `json:"difference_source,omitempty"`
	Policy   string                 `json:"difference_policy,omitempty"`
	Normal   string                 `json:"normal_control,omitempty"`
}

// CheckBuild compares the running implementation against a signed expectation.
// Reconstruct first without evaluating, so an actual policy regression is
// distinguishable from an invalid transcript.
func (r Regression) CheckBuild(ctx context.Context, bundle casework.Bundle, key ed25519.PublicKey) (BuildCheck, error) {
	result := BuildCheck{ID: r.ID, Input: r.InputSHA, Rules: r.Rules, Status: "unreviewed"}
	if err := r.CheckSignature(key); err != nil {
		return result, err
	}
	if r.Status == "unknown" || r.Controls == nil {
		result.Status = "insufficient"
		return result, nil
	}
	if !slices.Contains([]string{"signed", "released", "reviewed"}, r.Status) || r.Verdict != "pass" {
		return result, nil
	}
	if r.Catalog == nil || r.Runs <= 0 || r.Runs != len(r.Details) {
		return result, ErrRegressionIntegrity
	}
	result.Catalog = r.Catalog.Version
	if r.Rules != rulesVersion || result.Catalog != defenselab.CatalogVersion {
		result.Status = "outdated"
		return result, nil
	}
	if _, err := r.reconstruct(ctx, bundle, key, false); err != nil {
		return result, err
	}
	before := r.Details[r.Runs-1]
	expected := before
	expected.SHA = ""
	if digest, err := sum([]any{r.InputSHA, expected}); err != nil || digest != before.SHA {
		return result, ErrRegressionIntegrity
	}
	after, err := r.evaluate(ctx)
	if err != nil {
		return result, err
	}
	result.Expected, result.Actual = before.SHA, after.SHA
	result.Status = "unchanged"
	if before.SHA != after.SHA {
		if len(before.Branches) != len(after.Branches) {
			return result, ErrRegressionIntegrity
		}
		result.Status = "changed"
		pair := r.Plan.Steps[len(r.Plan.Steps)-1].Controls[0]
		if r.Denial != "" {
			for _, p := range r.Plan.Steps[len(r.Plan.Steps)-1].Controls {
				if p.Denied == r.Denial {
					pair = p
					break
				}
			}
		}
		result.Normal = r.nearest(pair.Read, "normal")
		// A signed pass requires the candidate to match every retained
		// observation. Those exact expected outcomes survive in the case.
		if before.HistoricalSHA != after.HistoricalSHA {
			result.Source = "history"
			history, err := defenselab.CompareWithHistory(ctx, *r.Controls, r.History, "")
			if err != nil {
				return result, err
			}
			for _, b := range history.Branches {
				if b.Policy != r.Candidate {
					continue
				}
				for j, actual := range b.Receipts {
					op := r.Controls.Operations[j]
					if actual.Outcome != op.Observed {
						result.Policy = b.Policy
						result.First = &defenselab.Difference{Operation: op.ID, Task: op.Task, Before: op.Observed, After: actual.Outcome, Reason: actual.Reason, Revision: actual.After}
						return result, nil
					}
				}
			}
		}
		for i, b := range after.Branches {
			if len(before.Branches[i].Receipts) != len(r.Catalog.Input.Operations) || before.Branches[i].Policy != b.Policy {
				return result, ErrRegressionIntegrity
			}
			diff := defenselab.Explain(r.Catalog.Input, b.Policy, before.Branches[i].Receipts, b.Receipts)
			if len(diff.Changes) > 0 {
				result.Source, result.Policy = "catalog", b.Policy
				result.First = &diff.Changes[0]
				break
			}
		}
	}
	return result, nil
}
