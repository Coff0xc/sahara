package atomicview

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestStaticRecognition(t *testing.T) {
	const input = `<!doctype html><html><head><title>Discard title</title></head>
<body><main style="--accent:#2855a0">
<table><tr><th>批次号<th>状态<th>操作<tr><td>Discard sample<td>pending<td><button>质检</button>
<tr><td>Discard sample 2<td>done<td><button>发货</button></table>
<article class="card"><p>产品：私有示例</p><span class="qty">9901</span></article>
<ul><li>在库：0<li>已发货：3</ul>
<dl style="display:grid;grid-template-columns:1fr 1fr;gap:9px"><dt>编号<dd>Discard id<dt>不明确<dd>Discard data</dl>
</main></body></html>`
	m, err := Recognize("factory-production-output", []byte(input), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Groups) != 4 || m.Palette != "cobalt" {
		t.Fatalf("groups=%d palette=%s", len(m.Groups), m.Palette)
	}
	expected := [][]string{{"id", "state", "inspect", "ship"}, {"fields.product", "quantity"}, {"fields.on_hand", "fields.shipped"}, {"id", ""}}
	for i, group := range m.Groups {
		var got []string
		for _, slot := range group.Slots {
			got = append(got, slot.Binding)
			if slot.Position == "" || slot.Reason == "" {
				t.Fatal("unexplained candidate", slot)
			}
		}
		if !slices.Equal(got, expected[i]) {
			t.Fatalf("group %d: %v", i, got)
		}
	}
	detail := m.Groups[3].Layout
	if detail.Kind != "grid2" || detail.Gap == nil || *detail.Gap != 9 {
		t.Fatal("lost structure")
	}
	data, err := json.Marshal(m)
	if err != nil || strings.Contains(string(data), "Discard") || strings.Contains(string(data), "私有示例") || strings.Contains(string(data), "9901") {
		t.Fatal("source material retained")
	}
}

func TestRecognizeStaticBoundaries(t *testing.T) {
	const base = `<article><p>编号：样例</p></article>`
	if _, err := Recognize("gov-service-requests", []byte(base), false); err == nil {
		t.Fatal("authorization")
	}
	if _, err := Recognize("unknown", []byte(base), true); err == nil {
		t.Fatal("resource")
	}
	for _, fragment := range []string{
		`<script>call()</script>`, `<form></form>`, `<img src="tracking">`, `<button onclick="x()">质检</button>`,
		`<a href="other">route</a>`, `<meta http-equiv="refresh" content="0">`, `<input>`, `<style></style>`,
		`<div style="background:url(other)"></div>`, `<svg></svg>`, `<button type=submit>submit</button>`,
		`<article>登录</article>`, `<div class="credential"></div>`, `<button type="button" type="submit"></button>`,
		strings.Repeat("<div>", 21), strings.Repeat("<hr>", 513), strings.Repeat(" ", MaxStaticBytes),
	} {
		if _, err := Recognize("factory-production-output", []byte(base+fragment), true); err == nil {
			t.Fatalf("accepted %.40s", fragment)
		}
	}
}

func TestVerticalAndRepeatedRows(t *testing.T) {
	input := `<section><table>
<tr><th>单号<td>示例甲<tr><th>件数<td>9<tr><th>操作<td><button>质检</button>
</table><ul><li><p>状态：甲</p><button>入库</button><li><p>状态：乙</p><button>入库</button></ul></section>`
	m, err := Recognize("factory-production-output", []byte(input), true)
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, group := range m.Groups {
		for _, slot := range group.Slots {
			keys = append(keys, slot.Binding)
		}
	}
	if !slices.Equal(keys, []string{"id", "quantity", "inspect", "state", "stock"}) {
		t.Fatal(keys)
	}
}

func TestCorrectedMappingHotLoad(t *testing.T) {
	const resource = "gov-service-requests"
	m, err := Recognize(resource, []byte(`<article><p>未标记：1</p><button>转交坐席</button></article>`), true)
	if err != nil {
		t.Fatal(err)
	}
	g := m.Groups[0]
	if g.Slots[0].Binding != "" || g.Slots[1].Binding != "handover" {
		t.Fatal("incorrect suggestion")
	}
	c := component{Version: 1, Authorized: true, Synthetic: true, Resource: resource, Palette: m.Palette, Density: "normal", Radius: "soft",
		Layout: node{Kind: "stack", Children: []node{g.Layout}}, Bindings: map[string]string{"f1": "fields.priority", "a1": "handover"}}
	dir := t.TempDir()
	t.Setenv("SAHARA_COMPONENT_DIR", dir)
	file := filepath.Join(dir, resource+".json")
	for _, palette := range []string{"teal", "plum", "nope", "teal"} {
		c.Palette = palette
		data, _ := json.Marshal(c)
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
		rendered := Template(resource)
		if palette == "nope" {
			if rendered != templates[resource] {
				t.Fatal("invalid override remained cached")
			}
		} else if !strings.Contains(rendered, "av-"+palette) || !strings.Contains(rendered, "fields.priority") || !strings.Contains(rendered, "转交坐席") || Template(resource) != rendered {
			t.Fatal("missing corrected mapping", palette)
		}
	}
}
