package atomicview

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Coff0xc/sahara/internal/bizsim"
)

func TestEmbeddedViews(t *testing.T) {
	t.Setenv("SAHARA_COMPONENT_DIR", "")
	entries, err := components.ReadDir("components")
	if err != nil || len(entries) == 0 {
		t.Fatal("missing components", err)
	}
	for _, entry := range entries {
		data, err := components.ReadFile("components/" + entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		v, err := Compile(data)
		if err != nil {
			t.Fatal(entry.Name(), err)
		}
		again, err := Compile(v.JSON())
		if err != nil || !bytes.Equal(again.JSON(), v.JSON()) || again.Template() != v.Template() ||
			v.Resource()+".json" != entry.Name() || Template(v.Resource()) != v.Template() {
			t.Fatal("component must survive import and embed without layout changes", entry.Name(), err)
		}
	}
	if Template("../factory-production-output") != "" || Template("other") != "" {
		t.Fatal("unexpected fallback")
	}
}

func TestFactoryLayoutAndActions(t *testing.T) {
	t.Setenv("SAHARA_COMPONENT_DIR", "")
	html := Template("factory-production-output")
	for _, want := range []string{
		`<template id="atomic-view"><section class="av-card av-teal av-normal av-soft">`,
		`模拟业务 · 虚构数据`, `<div class="av-stack"><div class="av-row"><strong class="av-heading">`,
		`data-atom-field="state"`, `data-atom-field="id"`, `data-atom-field="fields.product"`, `data-atom-field="fields.line"`,
		`<div class="av-grid3 av-tint"><div class="av-metric">`, `data-atom-field="quantity"`,
		`data-atom-field="fields.on_hand"`, `data-atom-field="fields.shipped"`, `<hr class="av-divider">`,
		`data-atom-action="inspect">质检</button>`, `data-atom-action="rework"`, `data-atom-action="reinspect"`,
		`data-atom-action="stock"`, `data-atom-action="ship"`,
	} {
		_, after, ok := strings.Cut(html, want)
		if !ok {
			t.Fatalf("expected fragment in layout order: %s", want)
		}
		html = after
	}
}

const desk = `{"version":1,"authorized":true,"synthetic":true,"resource":"gov-service-requests",
"palette":"cobalt","density":"compact","radius":"square",
"bindings":{"f1":"fields.priority","a1":"assign"},
"layout":{"kind":"stack","tone":"outline","children":[{"kind":"value","slot":"f1"},{"kind":"action","slot":"a1"}]}}`

func TestRemapLayout(t *testing.T) {
	input := strings.NewReplacer("gov-service-requests", "hospitality-room-inventory", "fields.priority", "fields.room_type", "assign", "checkin").Replace(desk)
	v, err := Compile([]byte(input))
	if err != nil || !strings.Contains(v.Template(), `class="av-stack av-outline"`) ||
		!strings.Contains(v.Template(), `data-atom-field="fields.room_type"`) ||
		!strings.Contains(v.Template(), `data-atom-action="checkin">入住`) {
		t.Fatal(v.Template(), err)
	}
}

func TestRegisteredViews(t *testing.T) {
	source := fstest.MapFS{}
	for _, resource := range bizsim.Resources() {
		cat, ok := lookup(resource)
		if !ok {
			t.Fatalf("missing catalog for %s", resource)
		}
		field := "fields." + strings.Fields(cat.fields)[0]
		action := strings.Fields(cat.actions)[0]
		input := strings.NewReplacer("gov-service-requests", resource, "fields.priority", field, "assign", action).Replace(desk)
		v, err := Compile([]byte(input))
		if err != nil {
			t.Fatal(resource, err)
		}
		source["components/"+resource+".json"] = &fstest.MapFile{Data: v.JSON()}
	}
	loaded := loadViews(source)
	for _, resource := range bizsim.Resources() {
		v, err := Compile(source["components/"+resource+".json"].Data)
		if err != nil || loaded[resource] == "" || loaded[resource] != v.Template() {
			t.Fatal("preview/installed mismatch", resource, err)
		}
	}
	wrong := fstest.MapFS{
		"components/hospitality-service-desk.json": &fstest.MapFile{Data: []byte(desk)},
		"components/gov-service-requests.json":     &fstest.MapFile{Data: []byte("{}")},
	}
	if len(loadViews(wrong)) != 0 {
		t.Fatal("wrong resource or invalid component installed")
	}
}

func TestStrictBoundary(t *testing.T) {
	if _, err := Compile([]byte(desk)); err != nil {
		t.Fatal(err)
	}
	for _, c := range [][2]string{
		{`"authorized":true`, `"authorized":false`}, {`"synthetic":true`, `"synthetic":false`},
		{`"version":1`, `"version":2`}, {`"version":1`, `"version":1,"version":1`},
		{`"a1":"assign"`, `"a1":"assign","\u00611":"assign"`},
		{`"version"`, `"Version"`}, {`"density"`, `"url":"remote","density"`},
		{`"outline"`, `null`}, {`"compact"`, `"compact external"`},
		{"fields.priority", "fields.room"}, {"fields.priority", "fields.password"},
		{"assign", "ship"}, {"assign", "create"}, {"assign", "workspace_open"},
		{"fields.priority", "{{record.id}}"}, {"stack", "form"}, {"value", "<input>"},
		{`"slot":"f1"`, `"slot":"a1"`}, {`"slot":"a1"`, `"slot":"f1"`},
		{`"slot":"a1"`, `"slot":"a1","style":"style"`},
		{`"slot":"a1"`, `"slot":"a1","script":"script"`},
		{"gov-service-requests", "unknown"}, {"cobalt", "red"}, {"compact", "wide"}, {"square", "custom"},
	} {
		bad := strings.Replace(desk, c[0], c[1], 1)
		if _, err := Compile([]byte(bad)); err == nil {
			t.Errorf("unexpectedly accepted %q", c[1])
		}
	}
	for _, bad := range []string{desk + desk, desk + strings.Repeat(" ", MaxBytes), desk + "\xff"} {
		if _, err := Compile([]byte(bad)); err == nil {
			t.Fatal("accepted invalid document")
		}
	}
	var base component
	if err := json.Unmarshal([]byte(desk), &base); err != nil {
		t.Fatal(err)
	}
	for _, wide := range []bool{false, true} {
		v := base
		for i := 0; i < 48; i++ {
			if wide {
				v.Layout.Children = append(v.Layout.Children, node{Kind: "divider"})
			} else if i < 6 {
				v.Layout = node{Kind: "stack", Children: []node{v.Layout}}
			}
		}
		data, _ := json.Marshal(v)
		if _, err := Compile(data); err == nil {
			t.Fatal("layout budget ignored")
		}
	}
}
