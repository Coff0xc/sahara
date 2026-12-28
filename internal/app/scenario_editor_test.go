package app

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

func scenarioEditorPath(t *testing.T, name string) string {
	t.Helper()
	path, err := filepath.Abs(filepath.Join("..", "..", "docs", "scenarios", name))
	if err != nil {
		t.Fatal("scenario editor path unavailable")
	}
	return path
}

// Check the shipped page without a browser. Compare decoded examples so that
// LF/CRLF checkout choices and formatting do not change the result.
func TestScenarioEditorContract(t *testing.T) {
	page := strings.ReplaceAll(string(updateRead(t, scenarioEditorPath(t, "editor.html"))), "\r\n", "\n")
	policy := regexp.MustCompile(`<meta http-equiv="Content-Security-Policy" content="([^"]+)">`).FindStringSubmatch(page)
	if len(policy) != 2 {
		t.Fatal("missing scenario editor content policy")
	}
	expected := []string{"default-src 'none'", "base-uri 'none'", "form-action 'none'", "connect-src 'none'", "object-src 'none'"}
	for _, kind := range []string{"style", "script"} {
		parts := strings.Split(page, "<"+kind+">")
		if len(parts) != 2 || strings.Count(page, "<"+kind) != 1 {
			t.Fatalf("expected one inline %s", kind)
		}
		body, _, ok := strings.Cut(parts[1], "</"+kind+">")
		if !ok || body == "" {
			t.Fatalf("incomplete %s", kind)
		}
		hash := sha256.Sum256([]byte(body))
		expected = append(expected, kind+"-src 'sha256-"+base64.StdEncoding.EncodeToString(hash[:])+"'")
	}
	if policy[1] != strings.Join(expected, "; ") {
		t.Fatal("editor policy or inline asset digest changed")
	}
	_, rest, hasExamples := strings.Cut(page, "const EXAMPLES = ")
	source, _, complete := strings.Cut(rest, ";\nconst TEMPLATES =")
	var examples map[string]any
	if !hasExamples || !complete || json.Unmarshal([]byte(source), &examples) != nil || len(examples) != 5 {
		t.Fatal("invalid embedded scenario collection")
	}
	for _, name := range []string{"device-handoff", "device-inventory", "artifact-search", "inventory-r1", "data-catalog"} {
		var want any
		sample := updateRead(t, scenarioEditorPath(t, "enterprise-"+name+".json"))
		if json.Unmarshal(sample, &want) != nil || want == nil || !reflect.DeepEqual(want, examples[name]) {
			t.Fatalf("embedded %s differs from the public scenario fixture", name)
		}
	}
}

func TestScenarioEditorBrowser(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON for offline scenario editor browser checks")
	}
	program := testSiteExecutable(t)
	pin, err := retentionDigest(t.Context(), program)
	if err != nil || pin == "" {
		t.Fatal("scenario compiler unavailable")
	}
	work := testPrivateParent(t)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, "-I", "-B", "-X", "utf8", scenarioEditorPath(t, "test_editor.py"))
	configureSiteCommand(cmd)
	cmd.Dir = work
	cmd.Env = append(offlineBrowserEnv(t, work), "SAHARA_TEST_SITE_EXECUTABLE="+program, "SAHARA_TEST_SITE_SHA256="+pin)
	out, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(out)) != "PASS offline scenario editor: 1360 + 390 + 320 px, three templates, r1/r2, 52 local compiler checks including expected refusals" {
		t.Fatalf("offline scenario verification incomplete: %v", err)
	}
	t.Log("checked three templates, two revisions, 1360, 390 and 320 px, and 52 local compiler calls")
}
