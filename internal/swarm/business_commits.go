package swarm

import "github.com/google/uuid"

const MaxBusinessCommits = 24

// BusinessCommits references previously admitted events only. Industry and
// action are resolved against the original evidence by the control plane.
type BusinessCommits struct {
	Generation int      `json:"generation"`
	Events     []string `json:"events"`
}

func (b BusinessCommits) Valid() bool {
	if b.Generation < 1 || len(b.Events) == 0 || len(b.Events) > MaxBusinessCommits {
		return false
	}
	seen := make(map[uuid.UUID]bool, len(b.Events))
	for _, ref := range b.Events {
		id, err := uuid.Parse(ref)
		if err != nil || id == uuid.Nil || id.String() != ref || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}
