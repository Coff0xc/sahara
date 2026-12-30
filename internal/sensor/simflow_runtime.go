package sensor

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/simflow"
)

func openSimFlow(cfg config.Config) (*simflow.Ledger, error) {
	if !cfg.SimFlowEnabled {
		return nil, nil
	}
	if err := cfg.ValidateSimFlow(); err != nil {
		return nil, err
	}
	// Validated operator settings only. No sensor ID, actor, IP or client label.
	realm := strings.Join([]string{"simflow-v1", cfg.EnterpriseSite, cfg.SimFlowSite, cfg.SimFlowGeneration}, "\x00")
	if path := cfg.SimFlowPostgresFile; path != "" {
		if !simFlowLocalDir(filepath.Dir(path)) {
			return nil, simflow.ErrLedgerUnavailable
		}
		if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() || !simFlowLocalVolume(path) {
			return nil, simflow.ErrLedgerUnavailable
		}
		return simflow.OpenPostgresLedger(path, realm)
	}
	dir := cfg.SimFlowDir
	if !simFlowLocalDir(dir) || privatefile.CheckDirectory(dir) != nil {
		return nil, errors.New("TRAP_SIMFLOW_DIR must be an existing private local directory without redirects")
	}
	ledger, err := simflow.OpenLedger(filepath.Join(dir, "simflow.db"), realm)
	if err != nil {
		return nil, errors.New("cannot initialize simulation ledger in TRAP_SIMFLOW_DIR")
	}
	return ledger, nil
}

// Walk from the volume root so a redirected parent is rejected before
// accessing the child. The private leaf must already exist.
func simFlowLocalDir(dir string) bool {
	root := filepath.VolumeName(dir) + string(filepath.Separator)
	if !simFlowLocalVolume(root) {
		return false
	}
	path := root
	for part := range strings.SplitSeq(dir[len(root):], string(filepath.Separator)) {
		path = filepath.Join(path, part)
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || !simFlowLocalVolume(path) {
			return false
		}
	}
	return true
}

// SimFlowSession belongs to exactly one protocol session. Detaching a
// workspace never copies records to or from the independent in-memory book.
type SimFlowSession struct {
	mu     sync.Mutex
	local  *simflow.Book
	ledger *simflow.Ledger
	code   string
}

// Do not expose the private binding when a session is formatted for diagnostics.
func (*SimFlowSession) String() string   { return "SimFlowSession" }
func (*SimFlowSession) GoString() string { return "SimFlowSession" }

func (v *Runtime) SimFlowEnabled() bool { return v.simFlow != nil }

func (v *Runtime) NewSimFlowSession() *SimFlowSession {
	return &SimFlowSession{local: simflow.New(), ledger: v.simFlow}
}

func (s *SimFlowSession) Shared() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.code != ""
}

func (s *SimFlowSession) Apply(scope string, cmd simflow.Command) simflow.Result {
	r, err := s.ApplyChecked(scope, cmd, nil)
	if err != nil {
		return simflow.Result{Status: 503, Code: "workspace_unavailable"}
	}
	return r
}

func checkedFlowResult(r simflow.Result, accept func(simflow.Result) error) (simflow.Result, error) {
	if accept != nil {
		if err := accept(r); err != nil {
			return simflow.Result{}, err
		}
	}
	return r, nil
}

// ApplyChecked serializes binding changes with the preview and its commit.
// The callback must not re-enter this session. A lost or expired binding
// stays attached until explicitly left, even if the user retries a write.
func (s *SimFlowSession) ApplyChecked(scope string, cmd simflow.Command, accept func(simflow.Result) error) (simflow.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.code == "" {
		return s.local.ApplyChecked(scope, cmd, accept)
	}
	checked := false
	r, err := s.ledger.ApplyChecked(s.code, cmd, func(r simflow.Result) error {
		checked = true
		_, err := checkedFlowResult(r, accept)
		return err
	})
	if !checked && errors.Is(err, simflow.ErrLedgerInvalid) {
		return checkedFlowResult(simflow.Result{Status: 404, Code: "workspace_unavailable"}, accept)
	}
	return r, err
}

// WorkspaceChecked returns a new code exactly once, separately from the
// result visible to the observation callback. As with ApplyChecked, the
// callback must not re-enter this session or be retried after a failed commit.
func (s *SimFlowSession) WorkspaceChecked(action, code string, accept func(simflow.Result) error) (simflow.Result, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	failure := func(status int, reason string) (simflow.Result, string, error) {
		r, err := checkedFlowResult(simflow.Result{Status: status, Code: reason}, accept)
		return r, "", err
	}
	if action != "workspace_open" && action != "workspace_create" && action != "workspace_leave" {
		return failure(400, "invalid_command")
	}
	// Disabled interactive clients never prompt for a continuation code.
	if s.ledger == nil {
		return failure(403, "workspace_disabled")
	}
	if (action == "workspace_open") != (code != "") {
		return failure(400, "invalid_command")
	}
	if s.code != "" && action != "workspace_leave" {
		return failure(409, "workspace_attached")
	}
	switch action {
	case "workspace_create":
		r := simflow.Result{Status: 200, Code: "workspace_created"}
		checked := false
		issued, err := s.ledger.CreateChecked(func() error {
			checked = true
			_, err := checkedFlowResult(r, accept)
			return err
		})
		if !checked && errors.Is(err, simflow.ErrLedgerCapacity) {
			return failure(429, "workspace_limit")
		}
		if err != nil {
			return simflow.Result{}, "", err
		}
		s.code = issued
		return r, issued, nil
	case "workspace_open":
		if err := s.ledger.Check(code); err != nil {
			if errors.Is(err, simflow.ErrLedgerInvalid) {
				return failure(404, "workspace_unavailable")
			}
			return simflow.Result{}, "", err
		}
		r, err := checkedFlowResult(simflow.Result{Status: 200, Code: "workspace_opened"}, accept)
		if err == nil {
			s.code = code
		}
		return r, "", err
	default: // workspace_leave
		if s.code == "" {
			return failure(409, "workspace_detached")
		}
		r, err := checkedFlowResult(simflow.Result{Status: 200, Code: "workspace_left"}, accept)
		if err == nil {
			s.code = ""
		}
		return r, "", err
	}
}
