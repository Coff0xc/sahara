// sahara-layout compiles authorized, offline page structures into data only.
package main

import (
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Coff0xc/sahara/internal/atomicview"
)

//go:embed editor.html
var editor string

//go:embed editor.js
var script string

func hash(text string) string {
	digest := sha256.Sum256([]byte(strings.ReplaceAll(text, "\r\n", "\n")))
	return base64.StdEncoding.EncodeToString(digest[:])
}

func editorPage(data []byte, signals map[string]string) []byte {
	source, _ := json.Marshal(signals)
	page := strings.Replace(editor, "/*PAGE_CSS*/", atomicview.PageCSS, 1)
	_, after, _ := strings.Cut(page, "<style>")
	css, _, _ := strings.Cut(after, "</style>")
	return []byte(strings.NewReplacer("{{CSS_HASH}}", hash(css), "{{HASH}}", hash(script),
		"/*EDITOR_JS*/", script, "{{LAYOUT}}", html.EscapeString(string(data)), "{{SIGNALS}}", html.EscapeString(string(source))).Replace(page))
}

const usage = `sahara-layout edit --authorized RESOURCE source.html new-editor.html
sahara-layout edit layout.page.json new-editor.html
sahara-layout check layout.page.json
sahara-layout install layout.page.json existing-directory`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

var errBadPath = errors.New("use clean local relative paths under the working directory, without links")

func local(root *os.Root, name string) bool {
	if !filepath.IsLocal(name) || filepath.Clean(name) != name || strings.ContainsAny(name, ":\x00") {
		return false
	}
	for dir := filepath.Dir(name); dir != "."; dir = filepath.Dir(dir) {
		info, err := root.Lstat(dir)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return false
		}
	}
	return true
}

func read(root *os.Root, name string, limit int64) ([]byte, error) {
	if !local(root, name) {
		return nil, errBadPath
	}
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errBadPath
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, errBadPath
	}
	defer f.Close()
	live, err := f.Stat()
	if err != nil || !os.SameFile(info, live) || !live.Mode().IsRegular() {
		return nil, errBadPath
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, errBadPath
	}
	return data, nil
}

func run(args []string) error {
	source := len(args) == 5 && args[0] == "edit" && args[1] == "--authorized"
	if !source && !(len(args) == 3 && (args[0] == "edit" || args[0] == "install") || len(args) == 2 && args[0] == "check") {
		return errors.New(usage)
	}
	root, err := os.OpenRoot(".")
	if err != nil {
		return errBadPath
	}
	defer root.Close()
	var layout atomicview.PageLayout
	var signals map[string]string
	if source {
		name := filepath.FromSlash(args[3])
		if filepath.Ext(name) != ".html" {
			return errBadPath
		}
		data, err := read(root, name, maxSource)
		if err != nil {
			return err
		}
		page, evidence, err := analyze(args[2], data)
		if err != nil {
			return err
		}
		layout = page
		signals = evidence
	} else {
		name := filepath.FromSlash(args[1])
		if filepath.Ext(name) != ".json" {
			return errBadPath
		}
		data, err := read(root, name, atomicview.MaxBytes)
		if err != nil {
			return err
		}
		page, err := atomicview.ParsePage(data)
		if err != nil {
			return err
		}
		layout = page
	}
	if args[0] == "check" {
		fmt.Println("OK", layout.Resource)
		return nil
	}
	data, err := json.MarshalIndent(layout, "", "  ")
	if err != nil {
		return err
	}
	name := filepath.FromSlash(args[len(args)-1])
	if args[0] == "edit" {
		if filepath.Ext(name) != ".html" {
			return errBadPath
		}
		data = editorPage(data, signals)
	} else {
		if !local(root, name) {
			return errBadPath
		}
		name = filepath.Join(name, layout.Resource+".page.json")
		data = append(data, '\n')
	}
	if !local(root, name) {
		return errBadPath
	}
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return errors.New("use a new output file in an existing local directory")
	}
	_, err = f.Write(data)
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return errors.New("incomplete output; do not install")
	}
	return nil
}
