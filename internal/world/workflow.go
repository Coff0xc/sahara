package world

import (
	"errors"
	"slices"
)

// Workflow binds the synthetic business object, its upstream data, and its
// SSH snapshot to explicitly reviewed asset identities.
type Workflow struct {
	PrimaryAsset  string `json:"primary_asset"`
	UpstreamData  string `json:"upstream_data"`
	SnapshotAsset string `json:"snapshot_asset"`
}

type WorkflowState struct {
	AssetID           string `json:"asset_id"`
	Alias             string `json:"alias"`
	OwnerGroup        string `json:"owner_group,omitempty"`
	UpstreamReady     bool   `json:"upstream_ready"`
	SnapshotAvailable bool   `json:"snapshot_available"`
	ReadMetadata      bool   `json:"read_metadata"`
	PreviewObject     bool   `json:"preview_object"`
	ReviewReceipt     bool   `json:"review_receipt"`
}

func (binding *Workflow) normalize(assets []Asset) error {
	if binding == nil {
		return nil
	}
	binding.PrimaryAsset = normalizeToken(binding.PrimaryAsset)
	binding.UpstreamData = normalizeToken(binding.UpstreamData)
	binding.SnapshotAsset = normalizeToken(binding.SnapshotAsset)
	kind := func(id string) string {
		for _, asset := range assets {
			if asset.ID == id {
				return asset.Kind
			}
		}
		return ""
	}
	if binding.PrimaryAsset == binding.UpstreamData ||
		!slices.Contains([]string{"service", "project", "data"}, kind(binding.PrimaryAsset)) ||
		kind(binding.UpstreamData) != "data" || kind(binding.SnapshotAsset) != "device" {
		return errors.New("workflow requires a business asset, distinct upstream data, and a snapshot device")
	}
	return nil
}

// WorkflowState uses the active graph. An unbound inventory remains a
// provenance record for older releases.
func (f *Frozen) WorkflowState() *WorkflowState {
	if f == nil || f.Inventory.Workflow == nil {
		return nil
	}
	inventory := f.Inventory
	binding := inventory.Workflow
	state := &WorkflowState{AssetID: binding.PrimaryAsset}
	for _, asset := range inventory.Assets {
		if asset.ID == binding.PrimaryAsset {
			state.Alias = asset.Alias
		}
	}
	var snapshotEdge bool
	for _, dependency := range inventory.Dependencies {
		if dependency.To != binding.UpstreamData {
			continue
		}
		switch {
		case dependency.From == binding.PrimaryAsset && dependency.Kind == "reads":
			state.UpstreamReady = true
		case dependency.From == binding.SnapshotAsset && dependency.Kind == "backs_up":
			snapshotEdge = true
		}
	}
	var snapshotReadable bool
	for _, assignment := range inventory.Assignments {
		if assignment.Asset != binding.PrimaryAsset && assignment.Asset != binding.SnapshotAsset {
			continue
		}
		for _, role := range inventory.Roles {
			if role.ID != assignment.Role {
				continue
			}
			canRead := slices.Contains(role.Permissions, "read_metadata")
			if assignment.Asset == binding.SnapshotAsset {
				snapshotReadable = snapshotReadable || canRead
				break
			}
			if canRead {
				if state.OwnerGroup == "" {
					state.OwnerGroup = role.Alias
				}
				state.ReadMetadata = true
			}
			state.PreviewObject = state.PreviewObject || slices.Contains(role.Permissions, "preview_object")
			state.ReviewReceipt = state.ReviewReceipt || slices.Contains(role.Permissions, "review_receipt")
			break
		}
	}
	state.SnapshotAvailable = state.UpstreamReady && snapshotEdge && snapshotReadable
	return state
}
