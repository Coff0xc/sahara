package bizsim

import (
	"maps"
	"slices"
	"sync"
)

// ResourceInfo is a compile-time catalog entry. A scene cannot add resources.
type ResourceInfo struct {
	ID         string `json:"id"`
	Group      string `json:"group"`
	SceneGroup string `json:"scene_group"`
	Name       string `json:"name"`
}

// Recipe is the shared server and UI contract. Check may reject a proposed
// transition or annotate its business fields; it is never sent to clients.
type Recipe struct {
	Resource   string                                          `json:"resource"`
	Group      string                                          `json:"group"`
	SceneGroup string                                          `json:"scene_group"`
	Name       string                                          `json:"name"`
	Object     string                                          `json:"object"`
	Unit       string                                          `json:"unit"`
	Capacity   int                                             `json:"capacity"`
	Reserved   []string                                        `json:"reserved"`
	States     map[string]string                               `json:"states"`
	Labels     map[string]string                               `json:"labels"`
	Steps      []Step                                          `json:"steps"`
	Check      func(Context, *Record, Command, *Record) string `json:"-"`
	// Guard is a read-only predicate run on projected records, including
	// before writes. Zero FlowVersion identifies a pre-upgrade record.
	Guard func(Context, Record, Step) bool `json:"-"`
}

type Step struct {
	From    string            `json:"from"`
	Action  string            `json:"action"`
	To      string            `json:"to"`
	Label   string            `json:"label"`
	Min     int               `json:"min"`
	Max     int               `json:"max"`
	Fields  []Field           `json:"fields"`
	Partial bool              `json:"partial"`
	When    map[string]string `json:"when,omitempty"`
}

type Field struct {
	Key     string   `json:"key"`
	Label   string   `json:"label"`
	Options []string `json:"options,omitempty"`
	Min     int      `json:"min"`
	Max     int      `json:"max"`
}

var (
	resourceInfo  = make(map[string]ResourceInfo)
	domains       = make(map[string]func(ResourceInfo) Recipe)
	exactRecipes  = make(map[string]Recipe)
	profiles      = make(map[string]Recipe)
	deriveRecords func(Context, []Record) []Record
	deriveTargets = make(map[string]bool)
	deriveSources = make(map[string][]string)
)

// RegisterDerivationSources limits the facts exposed to the deriver to
// the target and its declared ancestors. It is called only during init.
func RegisterDerivationSources(target string, sources ...string) {
	if target == "" || deriveSources[target] != nil {
		panic("bizsim: invalid derivation sources")
	}
	deriveSources[target] = append([]string{target}, sources...)
}

// All registrations are init-only. Domain construction is deferred until
// first use, after all catalog entries, legacy reducers and aliases exist.
func RegisterResource(info ResourceInfo) {
	if info.ID == "" || info.Group == "" || info.Name == "" || !slices.Contains(sceneGroups[:], info.SceneGroup) || resourceInfo[info.ID].ID != "" {
		panic("bizsim: invalid resource " + info.ID)
	}
	resourceInfo[info.ID] = info
}

func Resource(resource string) (ResourceInfo, bool) {
	info, ok := resourceInfo[resource]
	return info, ok
}

func RegisterDomain(group string, makeRecipe func(ResourceInfo) Recipe) {
	if group == "" || makeRecipe == nil || domains[group] != nil {
		panic("bizsim: invalid domain " + group)
	}
	domains[group] = makeRecipe
}

func RegisterRecipe(resource string, recipe Recipe) {
	if _, exists := exactRecipes[resource]; resource == "" || exists {
		panic("bizsim: invalid recipe " + resource)
	}
	exactRecipes[resource] = recipe.clone()
}

func RegisterDeriver(fn func(Context, []Record) []Record, targets ...string) {
	if fn == nil || deriveRecords != nil {
		panic("bizsim: invalid derivation")
	}
	deriveRecords = fn
	for _, target := range targets {
		deriveTargets[target] = true
	}
}

func (p Recipe) clone() Recipe {
	p.Labels = maps.Clone(p.Labels)
	p.States = maps.Clone(p.States)
	p.Reserved = slices.Clone(p.Reserved)
	p.Steps = slices.Clone(p.Steps)
	for i := range p.Steps {
		step := &p.Steps[i]
		step.When = maps.Clone(step.When)
		step.Fields = slices.Clone(step.Fields)
		for j := range step.Fields {
			step.Fields[j].Options = slices.Clone(step.Fields[j].Options)
		}
	}
	return p
}

var loadRecipes = sync.OnceFunc(func() {
	for id, info := range resourceInfo {
		if reducers[id] != nil || aliases[id] != "" {
			continue
		}
		p, exact := exactRecipes[id]
		if !exact {
			factory := domains[info.Group]
			if factory == nil {
				continue
			}
			p = factory(info)
		}
		if len(p.Steps) == 0 {
			continue
		}
		p = p.clone()
		p.Resource, p.Name, p.Group, p.SceneGroup = id, info.Name, info.Group, info.SceneGroup
		p.prepare()
		profiles[id] = p
		reducers[id] = reduceRecipe
		views[id] = recipeView
		seeders[id] = recipeSeeds
	}
})

func Profile(resource string) (Recipe, bool) {
	loadRecipes()
	p, ok := profiles[resource]
	return p.clone(), ok
}

// RecipeSummary is safe to return without cloning the full action tree.
type RecipeSummary struct {
	ResourceInfo
	Object string `json:"object"`
	Unit   string `json:"unit"`
}

func ProfileSummary(resource string) (RecipeSummary, bool) {
	loadRecipes()
	p, ok := profiles[resource]
	if !ok {
		return RecipeSummary{}, false
	}
	return RecipeSummary{ResourceInfo: resourceInfo[resource], Object: p.Object, Unit: p.Unit}, true
}
