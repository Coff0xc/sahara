package model

// PolicyReceipt describes the effective policy observed by an authenticated
// listener, including whether the node used live control or a cached policy.
type PolicyReceipt struct {
	Policy Policy `json:"policy"`
	State  string `json:"state"`
}

func (r PolicyReceipt) Valid() bool {
	p := r.Policy
	if p.Version < 1 || p.SamplePercent < 0 || p.SamplePercent > 100 ||
		(p.Mode != "observe" && p.Mode != "adaptive" && p.Mode != "paused") ||
		!ValidNarrativeProfile(p.NarrativeProfile) || (p.ExpiresAt != nil && *p.ExpiresAt <= 0) {
		return false
	}
	switch r.State {
	case "live":
		return true
	case "cached":
		return p.Mode != "adaptive" && !p.ChallengeEnabled && p.NarrativeProfile == ""
	case "paused":
		return p.Mode == "paused" && !p.ChallengeEnabled && p.SamplePercent == 0 && p.NarrativeProfile == "" && p.ExpiresAt == nil
	}
	return false
}
