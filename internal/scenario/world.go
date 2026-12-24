package scenario

import (
	"errors"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/world"
)

// PrepareInventory builds a new, independently publishable scenario revision.
// It never mutates the base scenario or its previously approved relationships.
func PrepareInventory(base Spec, input world.Input, site string) (Spec, world.Frozen, error) {
	if err := base.Validate(); err != nil {
		return Spec{}, world.Frozen{}, err
	}
	existing, err := enterpriseAt(base, site)
	if err != nil {
		return Spec{}, world.Frozen{}, err
	}
	frozen, err := world.Freeze(input, site, base.ID, base.Revision+1, existing.Inventory)
	if err != nil {
		return Spec{}, world.Frozen{}, err
	}
	next := base.Clone()
	next.Revision++
	next.Workflow.Enterprise, err = job.CompileEnterpriseForInventory(existing.Input, &frozen)
	if err != nil {
		return Spec{}, world.Frozen{}, err
	}
	if err := next.Validate(); err != nil {
		return Spec{}, world.Frozen{}, err
	}
	return next, frozen.Clone(), nil
}

func CompareInventories(before, after Spec, site string) (world.Diff, error) {
	for _, spec := range []Spec{before, after} {
		if err := spec.Validate(); err != nil {
			return world.Diff{}, err
		}
	}
	baseline, err := enterpriseAt(before, site)
	if err != nil {
		return world.Diff{}, err
	}
	next, err := enterpriseAt(after, site)
	if err != nil {
		return world.Diff{}, err
	}
	if before.ID != after.ID || before.Revision+1 != after.Revision || next.Inventory == nil {
		return world.Diff{}, errors.New("world diff requires successive revisions of one enterprise scenario")
	}
	return world.Compare(baseline.Inventory, *next.Inventory, site)
}

func enterpriseAt(spec Spec, site string) (*job.Enterprise, error) {
	if spec.Workflow == nil || spec.Workflow.Enterprise == nil || spec.Workflow.Enterprise.Input.Site != site {
		return nil, errors.New("an enterprise scenario for the expected site is required")
	}
	return spec.Workflow.Enterprise, nil
}
