package casework

import "errors"

// BusinessCheckpoint attests to the state served at the referenced primary
// event after the control service reconstructed it from its published release.
// It establishes a replay boundary without asserting coverage before it.
type BusinessCheckpoint struct {
	Event    string `json:"event_id"`
	Bundle   string `json:"bundle_sha256"`
	Workflow string `json:"workflow_sha256"`
}

type BusinessScope struct {
	Scenario, Site, Inventory, Asset string
	Generation                       int
}

func (f Fact) BusinessScope() BusinessScope {
	if f.Business == nil {
		return BusinessScope{}
	}
	p := f.Business
	return BusinessScope{f.ScenarioVersion, p.Site, p.InventorySHA256, p.Asset, p.Generation}
}

// CheckpointCandidates returns the earliest visible revision for each scope.
// Ties prefer the first retained receipt, then the canonical event identifier.
func CheckpointCandidates(facts []Fact) map[BusinessScope]Fact {
	result := make(map[BusinessScope]Fact)
	for _, fact := range facts {
		if fact.Business == nil {
			continue
		}
		scope := fact.BusinessScope()
		current := result[scope]
		if current.Business == nil || fact.Business.Revision < current.Business.Revision ||
			(fact.Business.Revision == current.Business.Revision && (fact.Received < current.Received ||
				fact.Received == current.Received && fact.ID < current.ID)) {
			result[scope] = fact
		}
	}
	return result
}

func validateCheckpoints(facts []Fact, checkpoints []BusinessCheckpoint) error {
	if len(checkpoints) == 0 {
		return nil
	}
	candidates := make(map[string]bool)
	for _, candidate := range CheckpointCandidates(facts) {
		candidates[candidate.ID] = candidate.Business.Revision > 1
	}
	previous := ""
	for _, checkpoint := range checkpoints {
		if !candidates[checkpoint.Event] || checkpoint.Event <= previous ||
			!businessSHA.MatchString(checkpoint.Bundle) || !businessSHA.MatchString(checkpoint.Workflow) {
			return errors.New("invalid authoritative business checkpoint")
		}
		previous = checkpoint.Event
	}
	return nil
}

func (b Bundle) HasBusinessProofs() bool {
	return b.Format == BusinessFormat || b.Format == CheckpointFormat
}
