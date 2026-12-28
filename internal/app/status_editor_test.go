package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/lureproto"
	"github.com/Coff0xc/sahara/internal/privatefile"
)

func statusEditorSource(t *testing.T, file string) string {
	t.Helper()
	path, err := filepath.Abs(filepath.Join("..", "..", "docs", "status-template-v2", file))
	if err != nil {
		t.Fatal("editor path unavailable")
	}
	return path
}

func readEditorFixture(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal("missing editor fixture")
	}
	return data
}

// These checks also run without Python, a browser or a running site.
func TestStatusTemplateEditorContract(t *testing.T) {
	raw := readEditorFixture(t, statusEditorSource(t, "editor.html"))
	page := strings.ReplaceAll(string(raw), "\r\n", "\n")
	policy := regexp.MustCompile(`<meta http-equiv="Content-Security-Policy" content="([^"]+)">`).FindStringSubmatch(page)
	if len(policy) != 2 || !strings.HasPrefix(policy[1], "default-src 'none';") {
		t.Fatal("missing offline policy")
	}
	for _, kind := range []string{"script", "style"} {
		parts := strings.Split(page, "<"+kind+">")
		if len(parts) != 2 {
			t.Fatalf("expected one embedded %s", kind)
		}
		body, _, ok := strings.Cut(parts[1], "</"+kind+">")
		sum := sha256.Sum256([]byte(body))
		if !ok || !strings.Contains(policy[1], kind+"-src 'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"';") {
			t.Fatalf("update the CSP digest after editing %s", kind)
		}
	}
	for _, directive := range []string{"connect-src 'none'", "base-uri 'none'", "object-src 'none'", "form-action 'none'"} {
		if !strings.Contains(policy[1], directive) {
			t.Fatal("missing offline restriction")
		}
	}
	for _, denied := range []string{"http:", "https:", "<script ", "unsafe-inline", "unsafe-eval", "innerHTML", "eval(", "fetch(", "localStorage", "sessionStorage", "indexedDB", "XMLHttpRequest", "WebSocket", "sendBeacon", "document.cookie"} {
		if strings.Contains(page, denied) {
			t.Fatal("unexpected active content or persistence in the offline editor")
		}
	}
	match := regexp.MustCompile(`(?m)^  const examples = (.+);$`).FindStringSubmatch(page)
	var examples map[string]json.RawMessage
	if len(match) != 2 || json.Unmarshal([]byte(match[1]), &examples) != nil || len(examples) != 3 {
		t.Fatal("editor presets unavailable")
	}
	for name, filename := range map[string]string{"print": "print-queue.example.json", "packing": "packing-line.example.json", "new": ""} {
		summary, err := lureproto.CheckStatusTemplate(examples[name])
		if err != nil || summary.Schema != "sahara.status.v2" {
			t.Fatalf("invalid %s preset", name)
		}
		if filename == "" {
			if summary.Components != 1 || summary.Phases != 2 || summary.WorstState != "ready" {
				t.Fatal("unexpected minimal preset")
			}
			continue
		}
		ref, err := lureproto.CheckStatusTemplate(readEditorFixture(t, statusEditorSource(t, filename)))
		if err != nil || ref != summary {
			t.Fatalf("preset %s differs from published example", name)
		}
	}
	// Exercise the common rejection corpus at the CLI even on hosts where
	// the optional Chromium driver has not been installed.
	statusEditorRejected(t)
}

// Reuse the exact rejected inputs in Go and the browser, including byte
// cases and number/key spellings a plain JSON.parse call would normalize.
func statusEditorRejected(t *testing.T) [][]byte {
	t.Helper()
	sample := lureproto.SampleStatusTemplateV2()
	invalid := [][]byte{
		{}, {0xff}, []byte("null"), []byte("[]"), []byte("\ufeff" + sample), []byte(sample + sample),
		[]byte(sample + strings.Repeat(" ", lureproto.MaxStatusBytes+1-len(sample))),
	}
	// Go and the browser must both reject oversized counts even if the
	// document is well under 8192 bytes and each entry would be legal.
	var extraComponents, extraSteps strings.Builder
	for i := 0; i < 11; i++ {
		fmt.Fprintf(&extraComponents, `{"name":"unit-%d","state":"ready","jobs":0,"capacity":1},`, i)
	}
	for i := 1; i <= 5; i++ {
		fmt.Fprintf(&extraSteps, `{"changes":[{"name":"renderer","state":"ready","jobs":%d}]},`, 2+i)
	}
	for _, pair := range [][2]string{
		{`"components": [`, `"components": [` + extraComponents.String()},
		{`"timeline": [`, `"timeline": [` + extraSteps.String()},
		{`"service":`, `"service":"duplicate", "serv\u0069ce":`},
		{`"jobs":11`, `"jobs":10,"jobs":11`},
		{`"capacity":12`, `"capacity":12,"extension":"never-render"`},
		{`"changes":`, `"Changes":`},
		{`"jobs":2`, `"jobs":2.0`},
		{`"jobs":11`, `"jobs":11e0`},
		{`"jobs":0`, `"jobs":null`},
		{`"jobs":0`, `"jobs":"0"`},
		{`"jobs":11`, `"jobs":-1`},
		{`"jobs":11`, `"jobs":13`},
		{`"capacity":12`, `"capacity":10001`},
		{`"state":"degraded","jobs":11`, `"state":"ready","jobs":2`},
		{`"name":"scheduler"`, `"name":"renderer"`},
		{`"name":"renderer","state":"degraded"`, `"name":"missing","state":"degraded"`},
		{`"name":"scheduler","state":"maintenance"`, `"name":"renderer","state":"maintenance"`},
		{`"changes":[{"name":"renderer","state":"degraded","jobs":11}]`, `"changes":[]`},
		{`"components": [`, `"components": [null,`},
		{`"name":"scheduler"`, `"name":"bad\n"`},
		{"degraded", "unavailable"}, {"2.0.0", "2.01.0"}, {"2.0.0", "1.2.1000"},
		{"print-queue", "<never-render>"}, {"print-queue", "demo-secret-queue"}, {"print-queue", "demo--queue"},
		{"print-queue", strings.Repeat("a", 25)}, {"sahara.status.v2", "sahara.status.v3"},
	} {
		if !strings.Contains(sample, pair[0]) {
			t.Fatal("rejected fixture source no longer matches the sample")
		}
		invalid = append(invalid, []byte(strings.Replace(sample, pair[0], pair[1], 1)))
	}
	for i, body := range invalid {
		var out, diagnostics bytes.Buffer
		err := runStatusTemplate(nil, bytes.NewReader(body), &out, &diagnostics)
		if !errors.Is(err, lureproto.ErrStatusTemplate) || out.Len() != 0 || diagnostics.Len() != 0 {
			t.Fatalf("unexpected CLI result for rejected fixture %d", i)
		}
	}
	// v1 is valid at the CLI, but deliberately outside this editor's scope.
	v1 := []byte(lureproto.SampleStatusTemplate())
	if _, err := lureproto.CheckStatusTemplate(v1); err != nil {
		t.Fatal("v1 example unavailable")
	}
	return append(invalid, v1)
}

func TestStatusTemplateEditorBrowser(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON for offline editor browser checks")
	}
	script, err := filepath.Abs(filepath.Join("testdata", "status_editor.py"))
	if err != nil {
		t.Fatal("editor test driver unavailable")
	}
	work := testPrivateParent(t)
	cases, err := json.Marshal(statusEditorRejected(t))
	if err != nil || privatefile.WriteExclusive(filepath.Join(work, "invalid.json"), cases) != nil {
		t.Fatal("cannot prepare rejected fixtures")
	}
	runOfflineReportCheck(t, python, script, work, statusEditorSource(t, "editor.html"), work)

	// Each artifact is a browser download. Run the real command against
	// a new private copy, using only fixed paths controlled by this test.
	var proofs map[string]lureproto.StatusSummary
	files := []string{"print", "packing", "new", "edited", "maximum", "normalized"}
	if json.Unmarshal(readEditorFixture(t, filepath.Join(work, "proofs.json")), &proofs) != nil || len(proofs) != len(files) {
		t.Fatal("incomplete browser results")
	}
	private := testPrivateParent(t)
	for _, name := range files {
		data := readEditorFixture(t, filepath.Join(work, name+".json"))
		path := filepath.Join(private, name+".status.json")
		if err := privatefile.WriteExclusive(path, data); err != nil {
			t.Fatal("cannot stage private download")
		}
		var out bytes.Buffer
		var actual lureproto.StatusSummary
		sum := sha256.Sum256(data)
		err := Run(t.Context(), []string{"status-template", "--file", path}, &out, io.Discard)
		if err != nil || json.Unmarshal(out.Bytes(), &actual) != nil || actual != proofs[name] || actual.SHA256 != hex.EncodeToString(sum[:]) {
			t.Fatalf("download %s does not match CLI preflight", name)
		}
	}
	boundary := readEditorFixture(t, filepath.Join(work, "boundary.json"))
	expected, err := lureproto.CheckStatusTemplate(boundary)
	if len(boundary) != lureproto.MaxStatusBytes || err != nil || expected != proofs["normalized"] {
		t.Fatal("normalization differs at the import byte limit")
	}
}
