// Package world freezes sanitized asset relationships for an enterprise scenario.
package world

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
)

const Version = 1

var identifier = regexp.MustCompile(`^[a-z][a-z0-9]*(?:[-_][a-z0-9]+)*$`)

type Input struct {
	Version      int          `json:"version"`
	Site         string       `json:"site"`
	Revision     int          `json:"revision"`
	Assets       []Asset      `json:"assets"`
	Roles        []Role       `json:"roles"`
	Assignments  []Assignment `json:"assignments"`
	Dependencies []Dependency `json:"dependencies"`
	Workflow     *Workflow    `json:"workflow,omitempty"`
}

type Asset struct {
	ID    string `json:"id"`
	Alias string `json:"alias"`
	Kind  string `json:"kind"`
}

type Role struct {
	ID          string   `json:"id"`
	Alias       string   `json:"alias"`
	Permissions []string `json:"permissions"`
}

type Assignment struct {
	Asset string `json:"asset"`
	Role  string `json:"role"`
}

type Dependency struct {
	From string `json:"from"`
	To   string `json:"to"`
	Kind string `json:"kind"`
}

type Frozen struct {
	ScenarioID       string `json:"scenario_id"`
	ScenarioRevision int    `json:"scenario_revision"`
	ParentSHA256     string `json:"parent_sha256,omitempty"`
	Inventory        Input  `json:"inventory"`
	SHA256           string `json:"sha256,omitempty"`
}

// Freeze normalizes a snapshot and binds it to a single scenario revision.
// The digest must be reviewed before the operator writes the scenario spec.
func Freeze(input Input, site, scenarioID string, scenarioRevision int, previous *Frozen) (Frozen, error) {
	normalized, err := normalize(input, site)
	if err != nil {
		return Frozen{}, err
	}
	frozen := Frozen{ScenarioID: scenarioID, ScenarioRevision: scenarioRevision, Inventory: normalized}
	if previous != nil {
		if err := previous.Validate(site); err != nil {
			return Frozen{}, err
		}
		if previous.ScenarioID != scenarioID || previous.ScenarioRevision >= scenarioRevision ||
			previous.Inventory.Revision+1 != normalized.Revision {
			return Frozen{}, errors.New("inventory must be the next revision of the same scenario")
		}
		if previous.Inventory.Workflow != nil && normalized.Workflow == nil {
			return Frozen{}, errors.New("an existing workflow binding must be supplied explicitly")
		}
		frozen.ParentSHA256 = previous.SHA256
	}
	if err := frozen.validateScope(); err != nil {
		return Frozen{}, err
	}
	frozen.SHA256 = frozen.digest()
	return frozen, nil
}

func (f Frozen) Validate(site string) error {
	if err := f.validateScope(); err != nil {
		return err
	}
	normalized, err := normalize(f.Inventory, site)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(normalized, f.Inventory) || f.SHA256 != f.digest() {
		return errors.New("frozen inventory differs from its canonical digest")
	}
	return nil
}

func (f Frozen) validateScope() error {
	if !validIdentifier(f.ScenarioID, 48) || f.ScenarioRevision < 1 || f.ScenarioRevision > 1_000_000 {
		return errors.New("invalid frozen inventory scenario scope")
	}
	parent, err := hex.DecodeString(f.ParentSHA256)
	hasParent := err == nil && len(parent) == sha256.Size && f.ParentSHA256 == strings.ToLower(f.ParentSHA256)
	if f.Inventory.Revision == 1 && f.ParentSHA256 != "" || f.Inventory.Revision > 1 && !hasParent {
		return errors.New("inventory revision requires the preceding approved digest")
	}
	return nil
}

func (f Frozen) digest() string {
	f.SHA256 = ""
	raw, _ := json.Marshal(f) // The frozen schema only contains JSON-serializable values.
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (f Frozen) Clone() Frozen {
	f.Inventory.Assets = clone(f.Inventory.Assets)
	f.Inventory.Roles = clone(f.Inventory.Roles)
	for i := range f.Inventory.Roles {
		f.Inventory.Roles[i].Permissions = clone(f.Inventory.Roles[i].Permissions)
	}
	f.Inventory.Assignments = clone(f.Inventory.Assignments)
	f.Inventory.Dependencies = clone(f.Inventory.Dependencies)
	if f.Inventory.Workflow != nil {
		binding := *f.Inventory.Workflow
		f.Inventory.Workflow = &binding
	}
	return f
}

func normalize(raw Input, site string) (Input, error) {
	if raw.Version != Version || raw.Revision < 1 || raw.Revision > 1_000_000 ||
		!validIdentifier(site, 32) || strings.Contains(site, "_") || normalizeToken(raw.Site) != site {
		return Input{}, errors.New("inventory schema, revision, or expected site does not match")
	}
	if len(raw.Assets) < 1 || len(raw.Assets) > 64 || len(raw.Roles) > 32 ||
		len(raw.Assignments) > 128 || len(raw.Dependencies) > 128 {
		return Input{}, errors.New("inventory exceeds the asset or relation limits")
	}
	result := Frozen{Inventory: raw}.Clone().Inventory
	result.Site = site
	assets, aliases := map[string]bool{}, map[string]bool{}
	for i, asset := range result.Assets {
		asset.ID, asset.Alias, asset.Kind = normalizeToken(asset.ID), normalizeToken(asset.Alias), normalizeToken(asset.Kind)
		if !validIdentifier(asset.ID, 40) || !strings.HasPrefix(asset.ID, "asset-") ||
			!validIdentifier(asset.Alias, 48) || !slices.Contains([]string{"service", "data", "device", "project"}, asset.Kind) {
			return Input{}, fmt.Errorf("assets[%d] requires a pseudonymous asset ID, alias, and supported kind", i)
		}
		if assets[asset.ID] || aliases[asset.Alias] {
			return Input{}, fmt.Errorf("assets[%d] duplicates an asset ID or alias", i)
		}
		assets[asset.ID], aliases[asset.Alias] = true, true
		result.Assets[i] = asset
	}
	if err := result.Workflow.normalize(result.Assets); err != nil {
		return Input{}, err
	}
	roles := map[string]bool{}
	clear(aliases)
	for i, role := range result.Roles {
		role.ID, role.Alias = normalizeToken(role.ID), normalizeToken(role.Alias)
		if !validIdentifier(role.ID, 40) || !strings.HasPrefix(role.ID, "role-") || !validIdentifier(role.Alias, 48) ||
			len(role.Permissions) < 1 || len(role.Permissions) > 3 {
			return Input{}, fmt.Errorf("roles[%d] requires a pseudonymous role ID, alias, and read-only permissions", i)
		}
		if roles[role.ID] || aliases[role.Alias] {
			return Input{}, fmt.Errorf("roles[%d] duplicates a role ID or alias", i)
		}
		permissions := map[string]bool{}
		for j, permission := range role.Permissions {
			permission = normalizeToken(permission)
			if permissions[permission] || !slices.Contains([]string{"read_metadata", "preview_object", "review_receipt"}, permission) {
				return Input{}, fmt.Errorf("roles[%d].permissions[%d] is repeated or unsupported", i, j)
			}
			permissions[permission] = true
			role.Permissions[j] = permission
		}
		slices.Sort(role.Permissions)
		roles[role.ID], aliases[role.Alias] = true, true
		result.Roles[i] = role
	}
	assignments := map[Assignment]bool{}
	for i, assignment := range result.Assignments {
		assignment.Asset, assignment.Role = normalizeToken(assignment.Asset), normalizeToken(assignment.Role)
		if !assets[assignment.Asset] || !roles[assignment.Role] || assignments[assignment] {
			return Input{}, fmt.Errorf("assignments[%d] has a missing or repeated asset-role relation", i)
		}
		assignments[assignment] = true
		result.Assignments[i] = assignment
	}
	dependencies := map[Dependency]bool{}
	for i, dependency := range result.Dependencies {
		dependency.From, dependency.To, dependency.Kind = normalizeToken(dependency.From), normalizeToken(dependency.To), normalizeToken(dependency.Kind)
		if !assets[dependency.From] || !assets[dependency.To] || dependency.From == dependency.To ||
			dependencies[dependency] || !slices.Contains([]string{"calls", "reads", "backs_up"}, dependency.Kind) {
			return Input{}, fmt.Errorf("dependencies[%d] has a missing, repeated, self-referencing or unsupported relation", i)
		}
		dependencies[dependency] = true
		result.Dependencies[i] = dependency
	}

	slices.SortFunc(result.Assets, func(a, b Asset) int { return cmp.Compare(a.ID, b.ID) })
	slices.SortFunc(result.Roles, func(a, b Role) int { return cmp.Compare(a.ID, b.ID) })
	slices.SortFunc(result.Assignments, func(a, b Assignment) int { return cmp.Compare(assignmentKey(a), assignmentKey(b)) })
	slices.SortFunc(result.Dependencies, func(a, b Dependency) int { return cmp.Compare(dependencyKey(a), dependencyKey(b)) })
	return result, nil
}

func normalizeToken(raw string) string {
	// Limit case folding to ASCII so similarly rendered Unicode code points
	// cannot silently turn into valid identifiers.
	return strings.Map(func(r rune) rune {
		if 'A' <= r && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, strings.TrimSpace(raw))
}

func validIdentifier(value string, maxLen int) bool {
	return len(value) <= maxLen && identifier.MatchString(value)
}

func clone[T any](values []T) []T {
	result := make([]T, len(values))
	copy(result, values)
	return result
}

func assignmentKey(assignment Assignment) string { return assignment.Asset + "\x00" + assignment.Role }
func dependencyKey(dependency Dependency) string {
	return dependency.From + "\x00" + dependency.To + "\x00" + dependency.Kind
}
