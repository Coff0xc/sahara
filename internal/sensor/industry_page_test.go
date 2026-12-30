package sensor

import (
	"encoding/json"
	"html"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/bizsim"
	"github.com/Coff0xc/sahara/internal/swarm"
)

func TestIndustryPage(t *testing.T) {
	if industryPage("<script>") != "" {
		t.Fatal("unregistered resource received a board")
	}
	for _, id := range bizsim.Resources() {
		doc := industryPage(id)
		_, rest, _ := strings.Cut(doc, `data-profile="`)
		payload, _, found := strings.Cut(rest, `"`)
		if !found {
			t.Fatalf("%s missing profile data", id)
		}
		want := "null"
		if p, ok := bizsim.Profile(id); ok {
			data, err := json.Marshal(p)
			if err != nil || p.Resource != id || p.Object == "" || p.Unit == "" || len(p.Steps) < 2 {
				t.Fatalf("%s incomplete workflow", id)
			}
			want = string(data)
		}
		if html.UnescapeString(payload) != want {
			t.Fatalf("%s wrong workflow", id)
		}
		for _, token := range []string{
			"隔离模拟", "虚构业务", "The MIT License", "The Tabler Authors",
			`data-resource="` + id + `"`, `data-canonical="` + bizsim.Canonical(id) + `"`,
			`id="column"`, `id="task"`, `id="insights"`, `id="discard"`, `appendAtomicView(`, `workspace_version`, `request_id`,
			`id="environment"`, "environmentChoice(form)", "共享空间续办", "PostgreSQL", "SQLite",
		} {
			if !strings.Contains(doc, token) {
				t.Fatalf("%s missing %s", id, token)
			}
		}
		for _, invalid := range []string{"<script src", "<link ", "innerHTML", "localStorage", "sessionStorage", "/*CSS*/", "/*JS*/", "<!--MODULE-->", "{{profile}}"} {
			if strings.Contains(doc, invalid) {
				t.Fatalf("%s unexpected %s", id, invalid)
			}
		}
		for _, tag := range []string{"style", "script"} {
			_, tail, _ := strings.Cut(doc, "<"+tag+">")
			content, _, ok := strings.Cut(tail, "</"+tag+">")
			if !ok || !strings.Contains(industryPageCSP(), tag+"-src "+fulfillmentHash(content)) {
				t.Fatalf("%s invalid %s policy", id, tag)
			}
		}
	}
}

func TestIndustryPageCachedLayout(t *testing.T) {
	t.Setenv("SAHARA_COMPONENT_DIR", t.TempDir())
	for _, id := range []string{"backup-database", "factory-quality-inspections"} {
		want := "null"
		if recipe, ok := bizsim.Profile(id); ok {
			encoded, err := json.Marshal(recipe)
			if err != nil {
				t.Fatal(err)
			}
			want = html.EscapeString(string(encoded))
		}
		// Reconstruct the unsplit template independently. Neither the
		// dynamic recipe nor the alias may change the fixed script policy.
		doc := strings.NewReplacer("{{resource}}", id, "{{canonical}}", bizsim.Canonical(id),
			"{{profile}}", want, "<!--MODULE-->", "").Replace(industryLayout)
		for range 2 {
			if industryPage(id) != doc {
				t.Fatalf("%s cached page differs from source layout", id)
			}
		}
	}
}

func TestIndustryPageLayout(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SAHARA_COMPONENT_DIR", dir)
	const id = "factory-production-output"
	initial := industryPage(id)
	layout := `{"version":1,"authorized":true,"synthetic":true,"resource":"factory-production-output",
		"palette":"teal","gap":16,"view":"list","blocks":[
		{"slot":"toolbar","span":4},{"slot":"title","span":8},{"slot":"filters","span":6},
		{"slot":"summary","span":6},{"slot":"history","span":4},{"slot":"board","span":8}]}`
	path := filepath.Join(dir, id+".page.json")
	if err := os.WriteFile(path, []byte(layout), 0600); err != nil {
		t.Fatal(err)
	}
	page := industryPage(id)
	if !strings.Contains(page, `id="atomic-page"`) || page == initial ||
		strings.Contains(industryPage("factory-quality-inspections"), `id="atomic-page"`) {
		t.Fatal("page template missing or visible on another resource")
	}
	for _, tag := range []string{"style", "script"} {
		_, tail, _ := strings.Cut(page, "<"+tag+">")
		content, _, ok := strings.Cut(tail, "</"+tag+">")
		if !ok || !strings.Contains(industryPageCSP(), tag+"-src "+fulfillmentHash(content)) {
			t.Fatalf("layout changed %s hash", tag)
		}
	}
	if err := os.WriteFile(path, []byte("{}"), 0600); err != nil || industryPage(id) != initial {
		t.Fatal("invalid layout did not fall back to the default board")
	}
}

func TestIndustryPageRoutes(t *testing.T) {
	v := &Runtime{}
	const from, to = "production-work-cell", "quality-surface"
	source, _ := swarm.Lookup(from)
	target, _ := swarm.Lookup(to)
	v.swarm.routes = map[string]swarm.Service{source.Path: source}
	if len(v.industryRoutes(from)) != 0 {
		t.Fatal("unpublished downstream shown")
	}
	v.swarm.routes[target.Path] = target
	out, in := v.industryRoutes(from), v.industryRoutes(to)
	if len(out) != 1 || len(in) != 1 || out[0].Path != target.Path ||
		in[0].Path != source.Path || out[0].State != "completed" {
		t.Fatal("missing published handoff")
	}
}

func TestIndustryPageAliasRoute(t *testing.T) {
	v := &Runtime{}
	room, _ := swarm.Lookup("hospitality-room-inventory")
	alias, _ := swarm.Lookup("hospitality-housekeeping")
	linen, _ := swarm.Lookup("hospitality-linen-inventory")
	v.swarm.routes = map[string]swarm.Service{alias.Path: alias, linen.Path: linen}
	back, next := v.industryRoutes(linen.ID), v.industryRoutes(alias.ID)
	if len(back) != 1 || back[0].From != room.ID || back[0].Path != alias.Path ||
		len(next) != 1 || next[0].Path != linen.Path {
		t.Fatal("handoff must use the published alias and keep the canonical source")
	}
	v.swarm.routes[room.Path] = room
	if got := v.industryRoutes(linen.ID); len(got) != 1 || got[0].Path != room.Path {
		t.Fatal("published canonical path must take priority")
	}
	delete(v.swarm.routes, room.Path)
	delete(v.swarm.routes, alias.Path)
	if len(v.industryRoutes(linen.ID)) != 0 {
		t.Fatal("withdrawn paths are not navigable")
	}
}
