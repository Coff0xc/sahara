package control

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
	"sync"
)

// Keep the source page directly usable by the offline viewer and UI fixtures.
// The embedded server can coalesce adjacent classic, deferred scripts and
// same-directory stylesheets. Anything else keeps its original load boundary.
type consoleBundle struct {
	index []byte
	files map[string][]byte
}

var consoleBundles = sync.OnceValue(func() consoleBundle {
	content, err := fs.Sub(assets, "web")
	if err != nil {
		return consoleBundle{}
	}
	return makeConsoleBundle(content)
})

func makeConsoleBundle(content fs.FS) consoleBundle {
	html, err := fs.ReadFile(content, "index.html")
	if err != nil {
		return consoleBundle{}
	}
	head, body, ok := strings.Cut(string(html), "</head>")
	if !ok {
		return consoleBundle{}
	}
	out := consoleBundle{files: make(map[string][]byte)}
	js := regexp.MustCompile(`^<script src="/assets/([a-z0-9-]+\.js)" defer></script>$`)
	css := regexp.MustCompile(`^<link rel="stylesheet" href="/assets/([a-z0-9-]+\.css)">$`)
	type asset struct{ file, kind string }
	lines := strings.Split(head, "\n")
	groups := make([]asset, len(lines))
	inert := false
	for i, line := range lines {
		tag := strings.TrimSpace(line)
		if strings.HasPrefix(tag, "<template") {
			inert = true
		}
		if tag == "</template>" {
			inert = false
		}
		if inert {
			continue
		}
		if match := js.FindStringSubmatch(tag); match != nil {
			switch match[1] {
			// These modules check optional globals during startup. Keep the
			// original lexical initialization order and individual failure paths.
			case "workflow-timeline.js", "workspace.js", "en.js", "language.js":
				continue
			}
			groups[i] = asset{match[1], "js"}
		} else if match := css.FindStringSubmatch(tag); match != nil {
			groups[i] = asset{match[1], "css"}
		}
	}
	for start := 0; start < len(lines); {
		kind := groups[start].kind
		end := start + 1
		if kind != "" {
			for end < len(lines) && groups[end].kind == kind {
				end++
			}
		}
		if end-start > 1 {
			var contentBytes bytes.Buffer
			for _, item := range groups[start:end] {
				raw, err := fs.ReadFile(content, item.file)
				if err != nil {
					return consoleBundle{}
				}
				if kind == "js" && !bytes.HasPrefix(bytes.TrimSpace(raw), []byte(`"use strict";`)) {
					return consoleBundle{}
				}
				if kind == "css" && (bytes.Contains(raw, []byte("@import")) || bytes.Contains(raw, []byte("@charset"))) {
					return consoleBundle{}
				}
				fmt.Fprintf(&contentBytes, "/* %s */\n", item.file)
				contentBytes.Write(raw)
				if kind == "js" {
					contentBytes.WriteString("\n;")
				}
				contentBytes.WriteByte('\n')
			}
			sum := sha256.Sum256(contentBytes.Bytes())
			name := fmt.Sprintf("workspace-%x.%s", sum[:12], kind)
			out.files[name] = contentBytes.Bytes()
			lines[start] = strings.Replace(lines[start], groups[start].file, name, 1)
			clear(lines[start+1 : end])
		}
		start = end
	}
	if len(out.files) > 0 {
		out.index = []byte(strings.Join(lines, "\n") + "</head>" + body)
	}
	return out
}
