package world

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

func syntheticInventory(t *testing.T, filename string) Input {
	t.Helper()
	raw, err := os.ReadFile("../../docs/scenarios/" + filename)
	if err != nil {
		t.Fatal(err)
	}
	var input Input
	if err := json.Unmarshal(raw, &input); err != nil {
		t.Fatal(err)
	}
	return input
}

func TestFreezeNormalizesAndVerifiesDirectSuccessor(t *testing.T) {
	const site = "northwind"
	const scenario = "artifact-search-test"
	input := syntheticInventory(t, "enterprise-inventory-r1.json")
	before, err := Freeze(input, site, scenario, 2, nil)
	if err != nil {
		t.Fatal(err)
	}
	changedOrder := Frozen{Inventory: input}.Clone().Inventory
	slices.Reverse(changedOrder.Assets)
	slices.Reverse(changedOrder.Roles)
	slices.Reverse(changedOrder.Assignments)
	slices.Reverse(changedOrder.Dependencies)
	for i := range changedOrder.Roles {
		slices.Reverse(changedOrder.Roles[i].Permissions)
	}
	changedOrder.Site = " NORTHWIND "
	changedOrder.Assets[0].ID = strings.ToUpper(changedOrder.Assets[0].ID)
	same, err := Freeze(changedOrder, site, scenario, 2, nil)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := json.Marshal(before)
	got, _ := json.Marshal(same)
	if !bytes.Equal(got, want) {
		t.Fatalf("normalization changed the reviewed inventory: %s / %s", got, want)
	}
	if input.Assets[0].ID != "Asset-Backup" || changedOrder.Assets[0].ID != "ASSET-INDEX" {
		t.Fatal("freeze mutated an input")
	}

	successor, err := Freeze(syntheticInventory(t, "enterprise-inventory-r2.json"), site, scenario, 3, &before)
	if err != nil || successor.ParentSHA256 != before.SHA256 || successor.SHA256 == before.SHA256 {
		t.Fatalf("parent binding: %+v %v", successor, err)
	}
	diff, err := Compare(&before, successor, site)
	if err != nil {
		t.Fatal(err)
	}
	expected := []Change{
		{Kind: "asset_renamed", ID: "asset-release", Before: "artifact-repository", After: "build-repository"},
		{Kind: "role_revoked", ID: "role-backup", Before: "backup-inspection"},
		{Kind: "role_renamed", ID: "role-review", Before: "release-review", After: "artifact-review"},
		{Kind: "permission_revoked", ID: "role-review", Before: "review_receipt"},
		{Kind: "assignment_revoked", ID: "asset-backup", Related: "role-backup"},
		{Kind: "dependency_removed", ID: "asset-backup", Related: "asset-index", Before: "backs_up"},
	}
	if !slices.Equal(diff.Changes, expected) {
		t.Fatalf("unexpected relation changes: %+v", diff.Changes)
	}
	forged := successor.Clone()
	forged.Inventory.Assets[0].Alias = "unapproved"
	if err := forged.Validate(site); err == nil || successor.Validate(site) != nil {
		t.Fatalf("tampered revision passed or mutated source: %v", err)
	}
	unrelated := before.Clone()
	unrelated.Inventory.Assets[0].Alias = "alternate-alias"
	unrelated.SHA256 = unrelated.digest()
	if _, err := Compare(&unrelated, successor, site); err == nil {
		t.Fatal("diff accepted a successor from a different parent")
	}
}

func TestFreezeRejectsInvalidRelationships(t *testing.T) {
	cases := map[string]func(*Input){
		"foreign site": func(input *Input) { input.Site = "another-site" },
		"revision gap": func(input *Input) { input.Revision = 2 },
		"duplicate asset": func(input *Input) {
			input.Assets = append(input.Assets, Asset{ID: " asset-backup ", Alias: "another-alias", Kind: "device"})
		},
		"duplicate role alias": func(input *Input) {
			input.Roles[1].Alias = " RELEASE-REVIEW "
		},
		"missing role":           func(input *Input) { input.Assignments[0].Role = "role-revoked" },
		"missing asset":          func(input *Input) { input.Dependencies[0].To = "asset-unknown" },
		"duplicate relation":     func(input *Input) { input.Dependencies = append(input.Dependencies, input.Dependencies[0]) },
		"self reference":         func(input *Input) { input.Dependencies[0].To = input.Dependencies[0].From },
		"remote address":         func(input *Input) { input.Assets[0].Alias = "example.com" },
		"Unicode lookalike":      func(input *Input) { input.Assets[0].Alias = "bacKup" },
		"unsupported permission": func(input *Input) { input.Roles[0].Permissions[0] = "write" },
	}
	for name, invalidate := range cases {
		t.Run(name, func(t *testing.T) {
			input := syntheticInventory(t, "enterprise-inventory-r1.json")
			invalidate(&input)
			if _, err := Freeze(input, "northwind", "artifact-search-test", 2, nil); err == nil {
				t.Fatal("invalid inventory accepted")
			}
		})
	}
}
