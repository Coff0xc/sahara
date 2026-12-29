package control

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/operator"
)

type workspaceBrowserRole struct {
	Session json.RawMessage `json:"session"`
	Before  string          `json:"before,omitempty"`
	After   string          `json:"after"`
}

func TestWorkspaceEntryBrowser(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON to run the isolated console test")
	}
	compare := os.Getenv("SAHARA_E40_COMPARE")
	var baseline fs.FS
	if compare != "" {
		if compare != "smoke" && compare != "full" {
			t.Fatal("unknown comparison mode")
		}
		frozen := filepath.Join("..", "..", "dist", "_enterprise-lab-02", "e40-web", "before", "web")
		baseline = os.DirFS(frozen)
		if _, err := fs.Stat(baseline, "index.html"); err != nil {
			t.Fatal("missing frozen local console")
		}
	}
	// Real synthetic accounts and scoped server responses, kept solely in the
	// fixture process. Log in once per role, excluding key derivation from both
	// sides of the frontend comparison.
	named := newControlFixture(t)
	scoped, p := policyFixture(t)
	for i, g := range p.Grants {
		if g.Role == operator.Auditor {
			p.Grants[i].Permissions = append(p.Grants[i].Permissions, scopedPermission(overviewRoute))
		}
	}
	installSitePolicy(t, scoped, p)
	roles := map[string]workspaceBrowserRole{}
	add := func(name string, f *controlFixture, role string) {
		key := provisionTestOperator(t, f, role)
		auth := f.request(t, http.MethodPost, operatorSessionURL, key, map[string]string{"password": testOperatorPass})
		if auth.Code != 201 {
			t.Fatal("synthetic login", name, auth.Code)
		}
		site := httptest.NewServer(f.server.Handler)
		t.Cleanup(site.Close)
		record := workspaceBrowserRole{Session: auth.Body.Bytes(), After: site.URL}
		if baseline != nil {
			static := http.StripPrefix("/assets/", http.FileServer(http.FS(baseline)))
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/":
					http.ServeFileFS(w, r, baseline, "index.html")
				case strings.HasPrefix(r.URL.Path, "/assets/"):
					static.ServeHTTP(w, r)
				default:
					f.server.Handler.ServeHTTP(w, r)
				}
			}))
			t.Cleanup(server.Close)
			record.Before = server.URL
		}
		roles[name] = record
	}
	add("hq", scoped, operator.Auditor)
	add("region", scoped, operator.Analyst)
	add("site", named, operator.Publisher)
	add("lab", named, operator.Auditor)

	deadline := 2 * time.Minute
	if compare == "full" {
		deadline = 12 * time.Minute
	}
	ctx, cancel := context.WithTimeout(t.Context(), deadline)
	defer cancel()
	input, err := json.Marshal(roles)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, python, "-B", "testdata/workspace_entry.py")
	cmd.Stdin = strings.NewReader(string(input) + "\n")
	cmd.Env = append(os.Environ(), "PYTHONUTF8=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		// Only print the script's public stage and status, never a request.
		for _, line := range strings.Split(string(out), "\n") {
			if strings.HasPrefix(line, "E40 ") {
				t.Log(line)
			}
		}
		t.Fatal("console check failed", err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "E40 ") {
			t.Log(line)
		}
	}
}
