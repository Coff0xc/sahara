package control

import (
	"slices"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/risk"
)

// Template keys are rendered in the operator's language. References are
// scoped to this read, never replayed from a previous case revision.
type caseSentence struct {
	Kind        string        `json:"kind"`
	Code        string        `json:"code"`
	Events      []string      `json:"events,omitempty"`
	Gap         *casework.Gap `json:"gap,omitempty"`
	Revision    int           `json:"revision"`
	ReviewID    string        `json:"review_id,omitempty"`
	RuleVersion string        `json:"rule_version,omitempty"`
}

func caseSummary(s casework.Snapshot) []caseSentence {
	var lines []caseSentence
	facts := map[string]casework.Fact{}
	for _, f := range s.Facts {
		facts[f.ID] = f
	}
	add := func(kind, code string, ids ...string) bool {
		for _, id := range ids {
			if _, ok := facts[id]; !ok {
				return false
			}
		}
		lines = append(lines, caseSentence{Kind: kind, Code: code, Events: ids, Revision: s.Case.Revision})
		return true
	}
	add("observation", "anchor", s.Case.Anchor)
	for _, edge := range s.Edges {
		add("observation", "verified", edge.Origin, edge.Destination)
	}
	if len(s.Edges) > 0 {
		add("alternative", "transferable", s.Edges[0].Origin, s.Edges[0].Destination)
	}
	var denials, reads, mismatches []string
	type objectVersion struct {
		site, asset          string
		generation, revision int
	}
	assets := map[objectVersion]casework.Fact{}
	for _, f := range s.Facts {
		switch f.Decision {
		case "validated_write_denied":
			if f.RiskVersion == risk.Version && f.Risk == "high" && (f.Business == nil || f.Business.ReplyStatus == 403) {
				denials = append(denials, f.ID)
			} else {
				add("unknown", "decision_conflict", f.ID)
			}
		case "input_did_not_match":
			mismatches = append(mismatches, f.ID)
		case "read_only_action":
			reads = append(reads, f.ID)
		}
		if f.Business == nil {
			continue
		}
		b := f.Business
		key := objectVersion{b.Site, b.Asset, b.Generation, b.Revision}
		prev, found := assets[key]
		if !found {
			add("observation", "revision", f.ID)
			assets[key] = f
		} else if prev.Business.State != b.State || prev.Business.SourceEvent != b.SourceEvent || prev.Business.InventorySHA256 != b.InventorySHA256 || prev.Business.EffectiveMS != b.EffectiveMS {
			add("unknown", "revision_conflict", prev.ID, f.ID)
		}
	}
	if len(denials) > 0 {
		add("impact", "denied_unchanged", denials...)
		for _, finding := range s.Findings {
			if finding.Version != casework.RuleVersion || finding.Rule != "verified-handoff-write-denied" || finding.Result != "matched" || len(finding.Support) < 3 {
				continue
			}
			if slices.ContainsFunc(finding.Support, func(id string) bool {
				return facts[id].Decision == "validated_write_denied" && !slices.Contains(denials, id)
			}) {
				continue
			}
			if add("observation", "handoff_denial", finding.Support...) {
				lines[len(lines)-1].RuleVersion = finding.Version
			}
		}
		add("next", "retest", denials[0])
	}
	if len(reads) > 0 {
		add("alternative", "read_only", reads...)
	}
	if len(mismatches) > 0 {
		add("alternative", "unmatched_input", mismatches...)
	}
	if len(s.Edges) == 0 && !slices.ContainsFunc(s.Gaps, func(g casework.Gap) bool {
		return g.Code == "handoff_inconsistent" || g.Code == "handoff_origin_missing" || g.Code == "handoff_destination_missing"
	}) {
		add("unknown", "no_verified_edge", s.Case.Anchor)
	}
	// A withdrawn event may later be associated again. Bind to the latest
	// association so loss of that event is not attributed to an old withdrawal.
	associated, withdrawn := map[string]string{}, map[string]string{}
	for _, r := range s.Reviews {
		switch r.Action {
		case "associate":
			associated[r.Event] = r.ID
		case "withdraw":
			withdrawn[r.Withdraws] = r.ID
		}
	}
	for _, f := range s.Related {
		id := associated[f.ID]
		if id == "" || withdrawn[id] != "" {
			continue
		}
		facts[f.ID] = f
		add("alternative", "manual", f.ID)
		lines[len(lines)-1].ReviewID = id
	}
	for _, gap := range s.Gaps {
		line := caseSentence{Kind: "unknown", Code: gap.Code, Gap: &gap, Revision: s.Case.Revision}
		if gap.Code == "review_evidence_unavailable" {
			line.ReviewID = associated[gap.Event]
			if id := withdrawn[line.ReviewID]; id != "" {
				line.Code, line.ReviewID = "withdrawn", id
			}
		}
		lines = append(lines, line)
	}
	return lines
}
