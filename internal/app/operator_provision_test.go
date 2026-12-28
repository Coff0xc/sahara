package app

import (
	"bytes"
	"encoding/json"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
)

func TestOperatorOIDCProvisionCLI(t *testing.T) {
	dir, err := privatefile.MkdirTemp(t.TempDir(), "control-")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	cfg := filepath.Join(dir, "synthetic.oidc.json")
	const fixture = `{"issuer":"https://identity.example.invalid/realm","origin":"https://console.example.invalid","authorization_endpoint":"https://identity.example.invalid/authorize","token_endpoint":"https://identity.example.invalid/token","jwks_uri":"https://identity.example.invalid/jwks","client_id":"synthetic-portal","client_secret":"synthetic-test-value-only","require_amr_mfa":true}`
	if err := privatefile.WriteExclusive(cfg, []byte(fixture)); err != nil {
		t.Fatal(err)
	}
	auditKey := strings.Repeat("a", 48)
	t.Setenv("TRAP_ADMIN_TOKEN", strings.Repeat("b", 48))
	t.Setenv("TRAP_SENSOR_TOKEN", strings.Repeat("c", 48))
	t.Setenv("TRAP_PRIVACY_KEY", strings.Repeat("d", 48))
	t.Setenv("TRAP_AUDIT_KEY", auditKey)
	t.Setenv("TRAP_OPERATOR_OIDC_FILE", cfg)
	t.Setenv("TRAP_CONTROL_TLS_CERT", filepath.Join(dir, "test.pem"))
	t.Setenv("TRAP_CONTROL_TLS_KEY", filepath.Join(dir, "test.key"))
	db, err := store.Open(t.Context(), filepath.Join(dir, "control.db"), auditKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	const subject = "opaque-synthetic-identity-identifier"
	args := []string{"enroll", "--state-dir", dir, "--id", "ops-one", "--role", "analyst", "--subject-stdin"}
	var stdout, stderr bytes.Buffer
	attempt := func(args []string, text string, accept bool) {
		t.Helper()
		stdout.Reset()
		stderr.Reset()
		err := runOperator(t.Context(), args, strings.NewReader(text), &stdout, &stderr)
		if (err == nil) != accept {
			t.Fatalf("unexpected enrollment outcome %v", err)
		}
		for _, priv := range []string{subject, "synthetic-test-value-only", "identity.example.invalid", "subject_digest"} {
			if strings.Contains(stdout.String()+stderr.String(), priv) || (err != nil && strings.Contains(err.Error(), priv)) {
				t.Fatal("identity material in response")
			}
		}
	}
	for _, invalid := range []string{"", subject + "\nextra\n", strings.Repeat("x", 256), subject + " "} {
		attempt(args, invalid, false)
	}
	attempt(args[:len(args)-1], subject, false)
	attempt(args, subject+"\r\n", true)
	var a operator.Account
	if json.Unmarshal(stdout.Bytes(), &a) != nil || a.ID != "ops-one" || a.Login != operator.OIDC || a.Role != operator.Analyst || a.Revision != 1 {
		t.Fatal("enrollment")
	}
	args[4] = "ops-two"
	attempt(args, subject, false)
	renew := []string{"renew", "--state-dir", dir, "--id", "ops-one", "--revision", "1", "--ttl", "2h"}
	attempt(renew, "", true)
	if json.Unmarshal(stdout.Bytes(), &a) != nil || a.Revision != 2 || a.Expires-a.Issued != 7200 {
		t.Fatal("renewal")
	}
	attempt(renew, "", false)
	reg := operator.Registry{StateDir: dir, AuditKey: auditKey}
	got, err := reg.FederatedAccount(t.Context(), operator.Identity{Issuer: "https://identity.example.invalid/realm", ClientID: "synthetic-portal", Subject: subject}, time.Now())
	if err != nil || got != a {
		t.Fatal("renewed subject binding", err)
	}
	attempt([]string{"history", "--state-dir", dir, "--id", "ops-one"}, "", true)
	t.Setenv("TRAP_CONTROL_TLS_CERT", "")
	t.Setenv("TRAP_CONTROL_TLS_KEY", "")
	attempt(args, "another-synthetic-identity", false)
}

func TestOperatorApprovalDoctor(t *testing.T) {
	root, site := testLocalSite(t)
	cfg, err := site.roleConfig(root, "control")
	if err != nil {
		t.Fatal(err)
	}
	check := func(users, approval string) {
		t.Helper()
		report := doctorReport{Passed: true}
		report.inspectOperators(t.Context(), cfg)
		got := map[string]string{}
		for _, c := range report.Checks {
			got[c.Name] = c.Status
		}
		if got["control.operators"] != users || got["control.evidence_approval"] != approval {
			t.Fatalf("operator checks %#v", got)
		}
	}
	check("disabled", "disabled")
	cfg.RequireEvidenceApproval = true
	check("disabled", "warn")
	for _, role := range []string{operator.Evidence, operator.Approver} {
		args := []string{"create", "--site", root, "--id", role, "--role", role, "--ttl", "1h", "--output", filepath.Join(t.TempDir(), "private", role+".token"), "--password-stdin"}
		if err := runOperator(t.Context(), args, strings.NewReader("synthetic test value only\n"), io.Discard, io.Discard); err != nil {
			t.Fatal(err)
		}
		if role == operator.Evidence {
			check("warn", "warn")
		}
	}
	check("warn", "pass")
	if err := Run(t.Context(), []string{"operator", "suspend", "--site", root, "--id", "approver", "--revision", "1"}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	check("warn", "warn")
}
