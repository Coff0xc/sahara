package engine

import "testing"

func TestWeightDoesNotDependOnCompatibilitySnapshot(t *testing.T) {
	original := Weights["scanner"]
	defer func() { Weights["scanner"] = original }()
	Weights["scanner"] = 100
	if Weight("scanner") != 5 {
		t.Fatal("compatibility snapshot changed the scoring rule")
	}
}
