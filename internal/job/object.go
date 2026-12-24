package job

import (
	"encoding/json"
	"regexp"
)

const (
	BusinessPermissionUnavailable = "business_permission_unavailable"
	BusinessSnapshotUnavailable   = "business_snapshot_unavailable"
	ReviewPermissionUnavailable   = "review_permission_unavailable"
)

// Object is the task's synthetic business state. A protocol's decision board
// can change independently after a verified handoff, while this view stays shared.
type Object struct {
	ID         string        `json:"id"`
	Kind       string        `json:"kind"`
	Name       string        `json:"name"`
	Revision   int           `json:"revision"`
	Scenario   string        `json:"scenario_version"`
	Generation int           `json:"deployment_generation,omitempty"`
	Expires    float64       `json:"expires_at"`
	Business   *BusinessView `json:"business,omitempty"`
}

func ReadObject(body string) (Object, bool) {
	var document struct {
		Object Object `json:"object"`
	}
	if json.Unmarshal([]byte(body), &document) != nil || document.Object.ID == "" {
		return Object{}, false
	}
	return document.Object, true
}

// RedactReferences removes workflow wire identifiers from the admin session view.
func RedactReferences(body string) string {
	return visibleReference.ReplaceAllString(body, "[reference]")
}

var visibleReference = regexp.MustCompile(`[0-9a-f]{32}`)
