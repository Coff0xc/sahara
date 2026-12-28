package scenario

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"
)

// ReleasePreflight binds the operator's check to the complete validated specification.
// It contains no generated credentials, deployment contents or user-supplied text.
type ReleasePreflight struct {
	WorkflowPreview
	SpecSHA256           string `json:"spec_sha256"`
	PlacementWindowValid bool   `json:"placement_window_valid"`
}

func PreflightRelease(spec Spec, now time.Time) (ReleasePreflight, error) {
	if spec.Workflow == nil {
		return ReleasePreflight{}, errors.New("workflow is required")
	}
	preview, err := PreviewWorkflow(spec)
	if err != nil {
		return ReleasePreflight{}, err
	}
	encoded, err := json.Marshal(spec)
	if err != nil {
		return ReleasePreflight{}, err
	}
	digest := sha256.Sum256(encoded)
	return ReleasePreflight{WorkflowPreview: preview, SpecSHA256: hex.EncodeToString(digest[:]), PlacementWindowValid: spec.validPlacementWindow(now)}, nil
}

func (s Spec) validPlacementWindow(now time.Time) bool {
	if now.IsZero() {
		return false
	}
	for _, placement := range s.Placements {
		if !placement.ExpiresAt.After(now) || placement.ExpiresAt.After(now.Add(365*24*time.Hour)) {
			return false
		}
	}
	return true
}
