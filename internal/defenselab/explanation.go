package defenselab

import "slices"

// Explain derives the causal differences outside the signed comparison.
// Changes in a reason alone do not imply any loss of business utility.
type Difference struct {
	Operation        string `json:"operation"`
	Task             string `json:"task"`
	Requires         string `json:"requires,omitempty"`
	Before           string `json:"baseline"`
	After            string `json:"candidate"`
	Reason           string `json:"reason"`
	OriginalRevision int    `json:"original_revision"`
	Revision         int    `json:"revision"`
}

type Explanation struct {
	Policy  string       `json:"policy"`
	First   string       `json:"first_difference,omitempty"`
	Direct  int          `json:"direct_denials"`
	Blocked int          `json:"downstream_unreachable"`
	Lost    []string     `json:"lost_tasks"`
	Changes []Difference `json:"changes"`
}

func Explain(in CaseInput, policy string, baseline, candidate []Receipt) Explanation {
	result := Explanation{Policy: policy, Lost: []string{}, Changes: []Difference{}}
	failed := map[string]bool{}
	for i, op := range in.Operations {
		if op.Class == "normal" && baseline[i].Outcome != "allowed" {
			failed[op.Task] = true
		}
	}
	for i, op := range in.Operations {
		a, b := baseline[i], candidate[i]
		if a.Outcome == b.Outcome && a.After == b.After {
			continue
		}
		if result.First == "" {
			result.First = op.ID
		}
		change := Difference{op.ID, op.Task, op.Requires, a.Outcome, b.Outcome, b.Reason, a.After, b.After}
		result.Changes = append(result.Changes, change)
		if a.Outcome != b.Outcome {
			switch b.Outcome {
			case "denied":
				result.Direct++
			case "unreachable":
				result.Blocked++
			}
		}
		if op.Class == "normal" && !failed[op.Task] && b.Outcome != "allowed" && !slices.Contains(result.Lost, op.Task) {
			result.Lost = append(result.Lost, op.Task)
		}
	}
	return result
}
