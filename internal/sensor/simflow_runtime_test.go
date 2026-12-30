package sensor

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/fernet"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/simflow"
)

func simulationConfig(t *testing.T) config.Config {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults()
	cfg.StateDir = filepath.Join(dir, "state")
	cfg.SimFlowEnabled = true
	cfg.SimFlowDir = filepath.Join(dir, "ledger")
	cfg.SimFlowSite, cfg.SimFlowGeneration = "lab-a", "run-1"
	cfg.SensorToken, cfg.PrivacyKey = strings.Repeat("s", 40), strings.Repeat("p", 40)
	cfg.EvidenceKey, err = fernet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := privatefile.Mkdir(cfg.SimFlowDir); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestSimFlowTwoRuntimes(t *testing.T) {
	cfg := simulationConfig(t)
	cfg.EnterpriseSite = "tenant-b/region-a/lab-a/region-a"
	a, err := NewHTTP(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	cfg.SensorID = "lab-ssh"
	b, err := NewTerminal(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	if !a.SimFlowEnabled() || !b.SimFlowEnabled() {
		t.Fatal("configured ledger disabled")
	}

	local := simflow.Command{Action: "create", Item: "SKU-1002", Quantity: 2, RequestID: "req"}
	list := simflow.Command{Action: "list"}
	http, ssh := a.NewSimFlowSession(), b.NewSimFlowSession()
	if http.Apply("http", local).Status != 200 || len(a.NewSimFlowSession().Apply("http", list).Orders) != 0 {
		t.Fatal("memory books not isolated")
	}
	created, code, err := http.WorkspaceChecked("workspace_create", "", nil)
	if err != nil || created.Code != "workspace_created" || !simflow.ValidLedgerCode(code) || !http.Shared() {
		t.Fatalf("create: %s %v", created.Code, err)
	}
	if strings.Contains(fmt.Sprintf("%+v %#v", http, http), code) {
		t.Fatal("diagnostics exposed a continuation code")
	}
	if got := http.Apply("http", list); got.Status != 200 || len(got.Orders) != 0 {
		t.Fatal("new shared book was not empty")
	}
	cmd := simflow.Command{Action: "create", Item: "SKU-1001", Quantity: 3, RequestID: "req"}
	if got := http.Apply("http", cmd); got.Status != 200 || got.Replayed {
		t.Fatal("shared write failed")
	}
	if got := ssh.Apply("ssh", list); got.Status != 200 || len(got.Orders) != 0 {
		t.Fatal("implicit sharing")
	}

	for _, alter := range []func(*config.Config){
		func(c *config.Config) { c.SimFlowSite = "lab-b" },
		func(c *config.Config) { c.SimFlowGeneration = "run-2" },
		func(c *config.Config) { c.EnterpriseSite = "tenant-a/region-a/lab-a/region-a" },
		func(c *config.Config) { c.EnterpriseSite = "" },
	} {
		other := cfg
		alter(&other)
		l, err := openSimFlow(other)
		if err != nil {
			t.Fatal(err)
		}
		s := (&Runtime{simFlow: l}).NewSimFlowSession()
		r, issued, err := s.WorkspaceChecked("workspace_open", code, nil)
		if closeErr := l.Close(); closeErr != nil {
			t.Error(closeErr)
		}
		if err != nil || r.Code != "workspace_unavailable" || issued != "" || s.Shared() {
			t.Fatal("wrong realm admitted")
		}
	}
	if r, issued, err := ssh.WorkspaceChecked("workspace_open", code, nil); err != nil || r.Status != 200 || issued != "" || !ssh.Shared() {
		t.Fatal("cross-runtime open failed")
	}
	if got := ssh.Apply("ssh", cmd); !got.Replayed || got.Order == nil || got.Order.Quantity != 3 {
		t.Fatal("lost replay across runtimes")
	}
	if r, _, err := http.WorkspaceChecked("workspace_leave", "", nil); err != nil || r.Status != 200 || http.Shared() {
		t.Fatal("leave failed")
	}
	if strings.Contains(fmt.Sprintf("%+v %#v", http, http), code) {
		t.Fatal("diagnostics exposed a continuation code")
	}
	if got := http.Apply("http", list); len(got.Orders) != 1 || got.Orders[0].Item != local.Item {
		t.Fatal("lost local order on leave")
	}
	if err := errors.Join(a.Close(), b.Close()); err != nil {
		t.Fatal(err)
	}
	if _, err := ssh.ApplyChecked("ssh", cmd, nil); err == nil || !ssh.Shared() {
		t.Fatal("closed ledger fell back to memory")
	}

	restarted, err := NewHTTP(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	resumed := restarted.NewSimFlowSession()
	if r, _, err := resumed.WorkspaceChecked("workspace_open", code, nil); err != nil || r.Status != 200 {
		t.Fatal("restart open failed")
	}
	view := resumed.Apply("new", list)
	if len(view.Orders) != 1 || view.Items[0].Reserved != 3 || len(resumed.Apply("new", simflow.Command{Action: "history"}).History) != 1 || !resumed.Apply("new", cmd).Replayed {
		t.Fatal("lost orders, inventory, history or receipt on restart")
	}
}

func TestSimFlowBindingChecks(t *testing.T) {
	l, err := openSimFlow(simulationConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	s := (&Runtime{simFlow: l}).NewSimFlowSession()
	code, err := l.Create()
	if err != nil {
		t.Fatal(err)
	}
	reject := func(action, input string, wantShared bool) {
		t.Helper()
		calls := 0
		r, out, err := s.WorkspaceChecked(action, input, func(r simflow.Result) error {
			calls++
			if r.Status != 200 || strings.Contains(r.Code, code) {
				t.Error("invalid preview")
			}
			return simflow.ErrLedgerCapacity
		})
		if calls != 1 || !errors.Is(err, simflow.ErrLedgerCapacity) || r.Status != 0 || out != "" || s.Shared() != wantShared {
			t.Fatalf("%s changed binding after refusal", action)
		}
	}
	reject("workspace_create", "", false)
	reject("workspace_open", code, false)
	if r, _, err := s.WorkspaceChecked("workspace_open", code, nil); err != nil || r.Status != 200 {
		t.Fatal("open failed")
	}
	reject("workspace_leave", "", true)
	for _, action := range []string{"workspace_create", "workspace_open"} {
		input := ""
		if action == "workspace_open" {
			input = code
		}
		if r, out, err := s.WorkspaceChecked(action, input, nil); err != nil || r.Code != "workspace_attached" || out != "" {
			t.Fatal("replaced active binding")
		}
	}
	calls := 0
	_, err = s.ApplyChecked("ssh", simflow.Command{Action: "create", Item: "SKU-1001", Quantity: 1}, func(simflow.Result) error { calls++; return simflow.ErrLedgerInvalid })
	if calls != 1 || !errors.Is(err, simflow.ErrLedgerInvalid) || len(s.Apply("ssh", simflow.Command{Action: "list"}).Orders) != 0 {
		t.Fatal("failed delivery retried or mutated the workspace")
	}
	// Simulate a binding that can no longer be resolved. A write must fail,
	// with the current binding retained until the user explicitly leaves.
	s.code = "sf1." + strings.Repeat("A", 32)
	calls = 0
	r, err := s.ApplyChecked("ssh", simflow.Command{Action: "create", Item: "SKU-1001", Quantity: 1}, func(r simflow.Result) error { calls++; return nil })
	if err != nil || r.Code != "workspace_unavailable" || r.Status != 404 || calls != 1 || !s.Shared() {
		t.Fatal("unavailable workspace fell back to memory")
	}
	if r, _, err := s.WorkspaceChecked("workspace_leave", "", nil); err != nil || r.Status != 200 || s.Shared() {
		t.Fatal("could not leave invalid binding")
	}
	if got := s.Apply("ssh", simflow.Command{Action: "list"}); got.Status != 200 || len(got.Orders) != 0 {
		t.Fatal("lost binding leaked a write")
	}
}

func TestSimFlowStartup(t *testing.T) {
	cfg := simulationConfig(t)
	root := cfg.SimFlowDir
	cfg.SimFlowDir = filepath.Join(root, "missing")
	cfg.SimFlowEnabled = false
	v, err := NewHTTP(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"workspace_create", "workspace_open", "workspace_leave"} {
		r, out, err := v.NewSimFlowSession().WorkspaceChecked(action, "", nil)
		if err != nil || v.SimFlowEnabled() || r.Status != 403 || r.Code != "workspace_disabled" || out != "" {
			t.Fatalf("%s: unexpected workspace while disabled", action)
		}
	}
	if err := v.Close(); err != nil {
		t.Fatal(err)
	}
	cfg.SimFlowEnabled = true
	if v, err := NewHTTP(t.Context(), cfg); err == nil || v != nil || !strings.Contains(err.Error(), "TRAP_SIMFLOW_DIR") {
		t.Fatal("missing directory silently ignored")
	}
	if _, err := os.Stat(cfg.SimFlowDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("directory created implicitly")
	}
	cfg.SimFlowDir = root
	if runtime.GOOS != "windows" {
		if err := os.Chmod(root, 0755); err != nil {
			t.Fatal(err)
		}
		if _, err := openSimFlow(cfg); err == nil {
			t.Fatal("non-private directory accepted")
		}
		if err := os.Chmod(root, 0700); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(filepath.Dir(root), "redirect")
	if err := os.Symlink(filepath.Dir(root), link); err == nil {
		redirect := cfg
		redirect.SimFlowDir = filepath.Join(link, filepath.Base(root))
		if _, err := openSimFlow(redirect); err == nil {
			t.Fatal("redirected parent accepted")
		}
	}
	if err := privatefile.WriteExclusive(filepath.Join(root, "simflow.db"), []byte("invalid database")); err != nil {
		t.Fatal(err)
	}
	if v, err := NewTerminal(t.Context(), cfg); err == nil || v != nil || !strings.Contains(err.Error(), "simulation ledger") {
		t.Fatal("broken ledger silently ignored")
	}
}
