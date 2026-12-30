package sensor

import (
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/bizsim"
)

func TestIndustryPage(t *testing.T) {
	if industryPage("<script>") != "" {
		t.Fatal("unregistered resource received a board")
	}
	for _, id := range bizsim.Resources() {
		doc := industryPage(id)
		for _, token := range []string{
			"隔离模拟", "虚构业务", "The MIT License", "The Tabler Authors",
			`data-resource="` + id + `"`, `data-canonical="` + bizsim.Canonical(id) + `"`,
			`id="column"`, `id="task"`, `appendAtomicView(`, `workspace_version`, `request_id`,
			`id="environment"`, "environmentChoice(form)", "共享空间续办", "PostgreSQL", "SQLite",
		} {
			if !strings.Contains(doc, token) {
				t.Fatalf("%s missing %s", id, token)
			}
		}
		for _, invalid := range []string{"<script src", "<link ", "innerHTML", "localStorage", "sessionStorage", "/*CSS*/", "/*JS*/"} {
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
