package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

type personalInvestigationUser struct {
	Key      string `json:"key"`
	Password string `json:"password"`
}

type personalInvestigationInput struct {
	URL   string                               `json:"url"`
	Admin string                               `json:"admin,omitempty"`
	Users map[string]personalInvestigationUser `json:"users"`
	Event string                               `json:"event"`
	Case  string                               `json:"case,omitempty"`
}

// This fixture runs no server in the test process. The product supervisor
// starts all three real roles via their normal private pipes, just as in
// self-test. Its synchronous exercise hook allows clean shutdown on Windows
// without delivering a console interrupt to the caller's process group.
func TestPersonalInvestigationBrowser(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON to run the isolated personal investigation")
	}
	if (os.Getenv("SAHARA_TEST_SITE_EXECUTABLE") == "") != (os.Getenv("SAHARA_TEST_SITE_SHA256") == "") {
		t.Fatal("the candidate executable and its pinned digest must be supplied together")
	}
	script, err := filepath.Abs(filepath.Join("testdata", "personal_investigation.py"))
	if err != nil {
		t.Fatal("invalid test script location")
	}
	binary := testSiteExecutable(t)
	work := siteSnapshotFolder(t)
	root, keys := filepath.Join(work, "调查练习 #1"), filepath.Join(work, "accounts")
	if privatefile.Mkdir(keys) != nil {
		t.Fatal("cannot prepare temporary credentials")
	}
	for _, name := range []string{"TRAP_AIDECOY_DATABASE", "TRAP_AIDECOY_GATEWAY", "TRAP_AIDECOY_EVIDENCE_KEY"} {
		t.Setenv(name, "")
	}
	// Chrome requires distinct Local and Roaming directories on Windows.
	// Never inherit the invoking operator's desktop profile.
	home := filepath.Join(work, "profile")
	local, roaming := filepath.Join(home, "AppData", "Local"), filepath.Join(home, "AppData", "Roaming")
	if privatefile.MkdirAll(local) != nil || privatefile.Mkdir(roaming) != nil {
		t.Fatal("cannot create isolated browser profile")
	}
	env := []string{"TEMP=" + work, "TMP=" + work, "TMPDIR=" + work, "HOME=" + home, "USERPROFILE=" + home, "LOCALAPPDATA=" + local, "APPDATA=" + roaming}
	for _, name := range []string{"SYSTEMROOT", "WINDIR", "PATH", "PATHEXT", "COMSPEC", "LANG", "LC_ALL"} {
		if v, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+v)
		}
	}
	run := func(stdin string, args ...string) []byte {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, args...)
		configureSiteCommand(cmd)
		cmd.Dir, cmd.Env, cmd.Stdin, cmd.Stderr = work, env, strings.NewReader(stdin), io.Discard
		result, err := cmd.Output()
		if err != nil {
			t.Fatalf("isolated CLI failed during %s", args[0])
		}
		return result
	}
	var ports []net.Listener
	args := []string{"setup", "--site", root, "--require-evidence-approval", "--json"}
	for _, flag := range []string{"--control-port", "--http-port", "--ssh-port"} {
		listener := wizardPort(t)
		ports = append(ports, listener)
		defer listener.Close()
		args = append(args, flag, strconv.Itoa(listener.Addr().(*net.TCPAddr).Port))
	}
	var site localSite
	if json.Unmarshal(run("", args...), &site) != nil || site.validate() != nil {
		t.Fatal("candidate setup returned an invalid site")
	}
	for _, listener := range ports {
		listener.Close()
	}
	cfg, err := site.roleConfig(root, "control")
	if err != nil || !cfg.RequireEvidenceApproval || cfg.ControlURL != "http://"+site.address("control") {
		t.Fatal("isolated strict site required")
	}
	input := personalInvestigationInput{URL: cfg.ControlURL, Admin: cfg.AdminToken, Users: map[string]personalInvestigationUser{}}
	for _, role := range []string{"analyst", "evidence", "approver"} {
		path := filepath.Join(keys, role+".token")
		password := rand.Text() + rand.Text()
		run(password+"\n", "operator", "create", "--site", root, "--id", "desk-"+role, "--role", role, "--password-stdin", "--output", path)
		key, err := readUpdateFile(path, 512)
		if err != nil || len(key) < 32 {
			t.Fatal("temporary operator credential unavailable")
		}
		input.Users[role] = personalInvestigationUser{Key: strings.TrimSpace(string(key)), Password: password}
		clear(key)
	}
	browserEnv := append([]string{}, env...)
	browserEnv = append(browserEnv, "PYTHONDONTWRITEBYTECODE=1", "PYTHONUTF8=1", "SAHARA_UI_CHROMIUM="+os.Getenv("SAHARA_UI_CHROMIUM"))
	cache := os.Getenv("PLAYWRIGHT_BROWSERS_PATH")
	if cache == "" && os.Getenv("SAHARA_UI_CHROMIUM") == "" {
		if base, err := os.UserCacheDir(); err == nil {
			cache = filepath.Join(base, "ms-playwright")
		}
	}
	if cache != "" {
		browserEnv = append(browserEnv, "PLAYWRIGHT_BROWSERS_PATH="+cache)
	}

	for round := 0; round < 2; round++ {
		run("", "doctor", "--site", root, "--json")
		runner := localSupervisor{root: root, executable: binary}
		runner.exercise = func(ctx context.Context) error {
			var status siteRuntimeStatus
			if json.Unmarshal(run("", "status", "--site", root, "--json"), &status) != nil || !status.Ready || len(status.Roles) != 3 {
				t.Fatal("candidate did not confirm isolated site readiness")
			}
			if round == 0 {
				sample := run("", "local", "--site", root, "--sample")
				for _, line := range strings.Split(string(sample), "\n") {
					if id, ok := strings.CutPrefix(line, "事件 ID  "); ok {
						input.Event = strings.TrimSpace(id)
					}
				}
				if uuid.Validate(input.Event) != nil {
					t.Fatal("no committed event reference from local sample")
				}
			} else {
				// Only the named analyst receives credentials after restart.
				input.Admin = ""
				input.Users = map[string]personalInvestigationUser{"analyst": input.Users["analyst"]}
			}
			body, err := json.Marshal(input)
			if err != nil {
				t.Fatal("cannot prepare local browser exercise")
			}
			defer clear(body)
			cmd := exec.CommandContext(ctx, python, "-I", "-B", "-X", "utf8", script)
			configureSiteCommand(cmd)
			cmd.Dir, cmd.Env, cmd.Stdin, cmd.Stderr = work, browserEnv, bytes.NewReader(body), io.Discard
			out, err := cmd.Output()
			var result struct {
				Case string `json:"case"`
				Step int    `json:"step"`
				OK   bool   `json:"ok"`
			}
			if json.Unmarshal(out, &result) != nil || err != nil || !result.OK || uuid.Validate(result.Case) != nil {
				t.Fatalf("personal investigation browser failed, round %d step %d", round+1, result.Step)
			}
			if round == 1 && input.Case != result.Case {
				t.Fatal("case changed across restart")
			}
			input.Case = result.Case
			return nil
		}
		func() {
			ctx, cancel := context.WithTimeout(t.Context(), 150*time.Second)
			defer cancel()
			if runner.run(ctx, io.Discard) != nil || ctx.Err() != nil || input.Case == "" {
				t.Fatal("isolated investigation lifecycle failed")
			}
		}()
		waitSiteStopped(t, root, site)
		checkPersonalInvestigation(t, root, cfg.AuditKey, input.Event, input.Case)
		run("", "verify-audit", "--site", root)
		t.Logf("round %d passed with one durable event, one closed case, separate readers and a verified audit chain", round+1)
	}
}

func checkPersonalInvestigation(t *testing.T, root, key, event, caseID string) {
	t.Helper()
	ctx := t.Context()
	path := filepath.Join(root, "control", "control.db")
	if !cleanLocalDatabase(path) {
		t.Fatal("investigation did not stop cleanly")
	}
	db, err := snapshotDatabase(path)
	if err != nil {
		t.Fatal("cannot check stopped investigation")
	}
	defer db.Close()
	report, err := verifyControlVersion(ctx, db, key, store.SchemaVersion)
	if err != nil || report.RetainedEvents != 1 || report.EncryptedEvidence != 1 || !report.AuditKeyExercised {
		t.Fatal("event, evidence or audit verification failed")
	}
	var session, approval string
	err = db.QueryRowContext(ctx, `SELECT c.anchor_session,r.id FROM investigation_cases c
 JOIN events e ON e.id=c.anchor_event AND e.session_id=c.anchor_session
 JOIN event_evidence v ON v.event_id=e.id
 JOIN siem_offsets o ON o.source_id=e.id AND o.kind='interaction'
 JOIN investigation_case_assignments a ON a.case_id=c.id
 JOIN evidence_access_requests r ON r.object_id=c.anchor_session AND r.resource='session'
 WHERE c.id=? AND c.anchor_event=? AND c.revision=1 AND e.method='GET' AND e.target='status'
 AND a.status='closed' AND a.owner='desk-analyst' AND a.version=2
 AND r.reason='case_review' AND r.requester='operator:desk-evidence'
 AND r.reviewer='operator:desk-approver' AND r.state='revoked' AND r.version=3`, caseID, event).Scan(&session, &approval)
	if err != nil || uuid.Validate(session) != nil || uuid.Validate(approval) != nil {
		t.Fatal("case, event, approval and assignment records did not match")
	}
	for _, q := range []struct {
		label, sql string
		want       int
	}{
		{"unique case", "SELECT count(*) FROM investigation_cases", 1},
		{"one opening recorded", "SELECT count(*) FROM audit WHERE action='case_opened'", 1},
		{"unique request", "SELECT count(*) FROM evidence_access_requests", 1},
		{"assignment count", "SELECT count(*) FROM investigation_case_assignment_history", 2},
		{"assignment", `SELECT count(*) FROM investigation_case_assignment_history WHERE actor='legacy:admin' AND action='assign' AND owner='desk-analyst' AND version=1 AND status='open'`, 1},
		{"close", `SELECT count(*) FROM investigation_case_assignment_history WHERE actor='operator:desk-analyst' AND action='close' AND owner='desk-analyst' AND version=2 AND status='closed'`, 1},
		{"no identity or report", `SELECT count(*) FROM audit WHERE action IN ('source_identity_accessed','investigation_exported')`, 0},
		{"single approved read", `SELECT count(*) FROM audit WHERE action='evidence_accessed'`, 1},
		{"requester and object match", `SELECT count(*) FROM audit a JOIN evidence_access_requests r
 ON json_extract(a.detail,'$.approval_id')=r.id AND json_extract(a.detail,'$.session_id')=r.object_id
 AND json_extract(a.detail,'$.actor_session')=r.session_ref AND json_extract(a.detail,'$.actor')=r.requester
 WHERE a.action='evidence_accessed'`, 1},
		{"denied before and after grant", `SELECT count(*) FROM audit WHERE action='operator_denied'
 AND json_extract(detail,'$.actor')='operator:desk-evidence'
 AND json_extract(detail,'$.route')='POST /api/v1/sessions/{session_id}/evidence'`, 2},
	} {
		var count int
		if db.QueryRowContext(ctx, q.sql).Scan(&count) != nil || count != q.want {
			t.Fatalf("investigation invariant failed: %s", q.label)
		}
	}
	var adminSearch, analystSearch, leaked int
	err = db.QueryRowContext(ctx, `SELECT
 count(*) FILTER(WHERE json_extract(detail,'$.actor')='legacy:admin'),
 count(*) FILTER(WHERE json_extract(detail,'$.actor')='operator:desk-analyst'),
 count(*) FILTER(WHERE instr(detail,?)>0 OR instr(detail,?)>0)
 FROM audit WHERE action='events_searched' AND json_extract(detail,'$.filters[0]')='event_id'
 AND json_extract(detail,'$.count')=1`, event, session).Scan(&adminSearch, &analystSearch, &leaked)
	if err != nil || adminSearch < 3 || analystSearch < 1 || leaked != 0 {
		t.Fatal("exact search audit metadata or redaction mismatch")
	}
	var previous int
	for _, step := range []struct{ action, actor, field, value string }{
		{"case_opened", "legacy:admin", "$.event_id", event},
		{"case_assignment_assign", "legacy:admin", "$.case_id", caseID},
		{"case_assignment_close", "operator:desk-analyst", "$.case_id", caseID},
		{"evidence_requested", "operator:desk-evidence", "$.request.id", approval},
		{"evidence_approved", "operator:desk-approver", "$.request.id", approval},
		{"evidence_accessed", "operator:desk-evidence", "$.approval_id", approval},
		{"evidence_revoked", "operator:desk-approver", "$.request.id", approval},
	} {
		var count, seq int
		err := db.QueryRowContext(ctx, `SELECT count(*),coalesce(min(id),0) FROM audit WHERE action=?
 AND json_extract(detail,'$.actor')=? AND json_extract(detail,?)=?`, step.action, step.actor, step.field, step.value).Scan(&count, &seq)
		if err != nil || count != 1 || seq <= previous {
			t.Fatalf("audit action mismatch: %s", step.action)
		}
		previous = seq
	}
}
