package world

import (
	"errors"
	"maps"
	"slices"
)

type Diff struct {
	Site           string         `json:"site"`
	ScenarioID     string         `json:"scenario_id"`
	BeforeSHA256   string         `json:"before_sha256,omitempty"`
	AfterSHA256    string         `json:"after_sha256"`
	BeforeWorkflow *WorkflowState `json:"before_workflow,omitempty"`
	AfterWorkflow  *WorkflowState `json:"after_workflow,omitempty"`
	Changes        []Change       `json:"changes"`
}

type Change struct {
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	Related string `json:"related,omitempty"`
	Before  string `json:"before,omitempty"`
	After   string `json:"after,omitempty"`
}

// Compare describes only a verified direct succession. A nil baseline
// supports reviewing a first import from an enterprise without an inventory.
func Compare(before *Frozen, after Frozen, site string) (Diff, error) {
	if err := after.Validate(site); err != nil {
		return Diff{}, err
	}
	var previous Input
	diff := Diff{Site: site, ScenarioID: after.ScenarioID, AfterSHA256: after.SHA256, BeforeWorkflow: before.WorkflowState(), AfterWorkflow: after.WorkflowState(), Changes: []Change{}}
	if before != nil {
		if err := before.Validate(site); err != nil {
			return Diff{}, err
		}
		if before.ScenarioID != after.ScenarioID || before.ScenarioRevision >= after.ScenarioRevision ||
			before.Inventory.Revision+1 != after.Inventory.Revision || before.SHA256 != after.ParentSHA256 {
			return Diff{}, errors.New("inventory revisions do not form a direct succession")
		}
		diff.BeforeSHA256, previous = before.SHA256, before.Inventory
	} else if after.Inventory.Revision != 1 {
		return Diff{}, errors.New("inventory diff requires the preceding approved revision")
	}
	diff.compareWorkflow(previous.Workflow, after.Inventory.Workflow)
	diff.compareAssets(previous.Assets, after.Inventory.Assets)
	diff.compareRoles(previous.Roles, after.Inventory.Roles)
	compareEntries(previous.Assignments, after.Inventory.Assignments, assignmentKey, func(b, a Assignment, existed, exists bool) {
		switch {
		case !existed:
			diff.Changes = append(diff.Changes, Change{Kind: "assignment_added", ID: a.Asset, Related: a.Role})
		case !exists:
			diff.Changes = append(diff.Changes, Change{Kind: "assignment_revoked", ID: b.Asset, Related: b.Role})
		}
	})
	compareEntries(previous.Dependencies, after.Inventory.Dependencies, dependencyKey, func(b, a Dependency, existed, exists bool) {
		switch {
		case !existed:
			diff.Changes = append(diff.Changes, Change{Kind: "dependency_added", ID: a.From, Related: a.To, After: a.Kind})
		case !exists:
			diff.Changes = append(diff.Changes, Change{Kind: "dependency_removed", ID: b.From, Related: b.To, Before: b.Kind})
		}
	})
	return diff, nil
}

func (diff *Diff) compareWorkflow(before, after *Workflow) {
	var left, right Workflow
	if before != nil {
		left = *before
	}
	if after != nil {
		right = *after
	}
	for _, field := range []struct{ name, before, after string }{
		{"primary_asset", left.PrimaryAsset, right.PrimaryAsset},
		{"upstream_data", left.UpstreamData, right.UpstreamData},
		{"snapshot_asset", left.SnapshotAsset, right.SnapshotAsset},
	} {
		if field.before != field.after {
			diff.Changes = append(diff.Changes, Change{Kind: "workflow_binding_changed", ID: field.name, Before: field.before, After: field.after})
		}
	}
}

func (diff *Diff) compareAssets(before, after []Asset) {
	compareEntries(before, after, func(value Asset) string { return value.ID }, func(b, a Asset, existed, exists bool) {
		switch {
		case !existed:
			diff.Changes = append(diff.Changes, Change{Kind: "asset_added", ID: a.ID, After: a.Alias})
		case !exists:
			diff.Changes = append(diff.Changes, Change{Kind: "asset_removed", ID: b.ID, Before: b.Alias})
		default:
			if b.Alias != a.Alias {
				diff.Changes = append(diff.Changes, Change{Kind: "asset_renamed", ID: a.ID, Before: b.Alias, After: a.Alias})
			}
			if b.Kind != a.Kind {
				diff.Changes = append(diff.Changes, Change{Kind: "asset_kind_changed", ID: a.ID, Before: b.Kind, After: a.Kind})
			}
		}
	})
}

func (diff *Diff) compareRoles(before, after []Role) {
	compareEntries(before, after, func(value Role) string { return value.ID }, func(b, a Role, existed, exists bool) {
		switch {
		case !existed:
			diff.Changes = append(diff.Changes, Change{Kind: "role_added", ID: a.ID, After: a.Alias})
		case !exists:
			diff.Changes = append(diff.Changes, Change{Kind: "role_revoked", ID: b.ID, Before: b.Alias})
		default:
			if b.Alias != a.Alias {
				diff.Changes = append(diff.Changes, Change{Kind: "role_renamed", ID: a.ID, Before: b.Alias, After: a.Alias})
			}
			for _, permission := range b.Permissions {
				if !slices.Contains(a.Permissions, permission) {
					diff.Changes = append(diff.Changes, Change{Kind: "permission_revoked", ID: a.ID, Before: permission})
				}
			}
			for _, permission := range a.Permissions {
				if !slices.Contains(b.Permissions, permission) {
					diff.Changes = append(diff.Changes, Change{Kind: "permission_granted", ID: a.ID, After: permission})
				}
			}
		}
	})
}

func compareEntries[T any](before, after []T, key func(T) string, compare func(b, a T, existed, exists bool)) {
	left, right, keys := map[string]T{}, map[string]T{}, map[string]bool{}
	for _, item := range before {
		id := key(item)
		left[id], keys[id] = item, true
	}
	for _, item := range after {
		id := key(item)
		right[id], keys[id] = item, true
	}
	for _, id := range slices.Sorted(maps.Keys(keys)) {
		b, existed := left[id]
		a, exists := right[id]
		compare(b, a, existed, exists)
	}
}
