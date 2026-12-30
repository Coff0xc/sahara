package main

import (
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"html"
	"strings"

	"github.com/Coff0xc/sahara/internal/atomicview"
	"github.com/Coff0xc/sahara/internal/bizsim"
)

//go:embed preview.html
var page string

//go:embed preview.js
var script string

//go:embed preview.css
var style string

type frame struct {
	Record  bizsim.Record  `json:"record"`
	Command bizsim.Command `json:"command"`
	Next    map[string]int `json:"next"`
}

func hash(code string) string {
	sum := sha256.Sum256([]byte(strings.ReplaceAll(code, "\r\n", "\n")))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}

func preview(view atomicview.View) ([]byte, error) {
	frames, err := simulate(view.Resource())
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(frames)
	if err != nil {
		return nil, err
	}
	// No component bytes are interpolated into code. JSON is generated solely
	// by the local engine from built-in sample commands and escaped by Marshal.
	js := atomicview.JS + "\nconst steps = " + string(data) + ";\n" + script
	css := style + "\n" + atomicview.CSS
	return offlineHTML(page, css, js, view.Template(), html.EscapeString(string(view.JSON()))), nil
}

//go:embed mapping.html
var editorPage string

//go:embed mapping.js
var editorScript string

//go:embed mapping.css
var editorStyle string

func mappingEditor(m atomicview.Mapping) ([]byte, error) {
	frames, err := simulate(m.Resource)
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(struct {
		Mapping atomicview.Mapping
		Frames  []frame
	}{m, frames})
	if err != nil {
		return nil, err
	}
	return offlineHTML(editorPage, editorStyle+"\n"+atomicview.CSS, atomicview.JS+"\nconst review = "+string(data)+";\n"+editorScript, "", ""), nil
}

func offlineHTML(document, css, js, card, source string) []byte {
	document = strings.NewReplacer("/*SCRIPT*/", js, "/*STYLE*/", css, "<!--CARD-->", card, "<!--SOURCE-->", source,
		"SCRIPT_HASH", hash(js), "STYLE_HASH", hash(css)).Replace(document)
	return []byte(document)
}
