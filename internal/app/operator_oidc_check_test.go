package app

import (
	"bytes"
	"encoding/json"
	"maps"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
)

func TestOrganizationOperatorPreflightCLI(t *testing.T) {
	ctx := t.Context()
	dir, pki := siteSnapshotFolder(t), siteSnapshotFolder(t)
	t.Chdir(dir)
	const profile = `{"issuer":"https://localhost/organization","origin":"https://127.0.0.1","authorization_endpoint":"https://localhost/auth","token_endpoint":"https://localhost/token","jwks_uri":"https://localhost/keys","client_id":"fiction","client_secret":"synthetic-only-never-used"}`
	tlsCert, _, tlsKey, err := newLoopbackSensorPair()
	if err != nil {
		t.Fatal("certificate setup")
	}
	defer clear(tlsKey)
	for name, body := range map[string][]byte{"control.pem": tlsCert, "control.key": tlsKey, "operator.oidc.json": []byte(profile)} {
		if privatefile.WriteExclusive(filepath.Join(pki, name), body) != nil {
			t.Fatal("test profile setup")
		}
	}
	audit := strings.Repeat("audit-test", 5)
	lines := []string{
		"TRAP_ADMIN_TOKEN=" + strings.Repeat("a", 48), "TRAP_AUDIT_KEY=" + audit,
		"TRAP_SENSOR_TOKEN=" + strings.Repeat("s", 48), "TRAP_PRIVACY_KEY=" + strings.Repeat("p", 48),
		"TRAP_CONTROL_TLS_KEY=" + filepath.Join(pki, "control.key"), "TRAP_CONTROL_TLS_CERT=" + filepath.Join(pki, "control.pem"),
		"TRAP_OPERATOR_OIDC_FILE=" + filepath.Join(pki, "operator.oidc.json"), "TRAP_REQUIRE_OPERATOR_OIDC=false",
	}
	if privatefile.WriteExclusive(filepath.Join(dir, ".env"), []byte(strings.Join(lines, "\n")+"\n")) != nil {
		t.Fatal("test control profile")
	}
	db, err := store.Open(ctx, filepath.Join(dir, "control.db"), audit)
	if err != nil || db.Close() != nil {
		t.Fatal("test database")
	}
	const synthetic = "synthetic-staff-subject"
	run := func(input string, args ...string) ([]byte, error) {
		t.Helper()
		var out, diag bytes.Buffer
		err := runOperator(ctx, args, strings.NewReader(input), &out, &diag)
		for _, secret := range []string{dir, pki, synthetic, audit, "synthetic-only-never-used", "BEGIN PRIVATE KEY"} {
			if strings.Contains(out.String()+diag.String(), secret) || err != nil && strings.Contains(err.Error(), secret) {
				t.Fatal("private data in preflight output")
			}
		}
		return out.Bytes(), err
	}
	check := []string{"oidc-check", "--state-dir", dir}
	if _, err := run("", "create", "--state-dir", dir, "--id", "local-one", "--role", "administrator"); err == nil {
		t.Fatal("administrator allowed local sign-in")
	}
	if _, err := run(synthetic+"\n", "enroll", "--state-dir", dir, "--id", "company", "--role", "administrator", "--subject-stdin"); err != nil {
		t.Fatal("OIDC administrator enrollment failed", err)
	}
	t.Setenv("TRAP_REQUIRE_OPERATOR_OIDC", "true")
	before := storageFiles(t, dir)
	for _, bad := range [][]string{append(check, "--state-dir", dir), append(check, "--site", dir), {"oidc-check", "--state-dir", "."}} {
		if got, err := run("", bad...); err == nil || len(got) != 0 {
			t.Fatal("invalid target accepted")
		}
	}
	data, err := run("", check...)
	var result control.OperatorCheck
	if err == nil || json.Unmarshal(data, &result) != nil || !result.ProfileChecked || result.Required || result.Ready || result.Verified != 0 || result.Administrators != 1 {
		t.Fatal("unverified administrator allowed or ambient login policy used", err)
	}
	candidate := filepath.Join(pki, "alternate.oidc.json")
	if privatefile.WriteExclusive(candidate, []byte(strings.Replace(profile, "fiction", "second-client", 1))) != nil {
		t.Fatal("cannot prepare alternate profile")
	}
	candidateFiles := storageFiles(t, pki)
	got, err := run("", append(check, "--oidc-file", candidate)...)
	if err == nil || !bytes.Contains(got, []byte(`"candidate":true`)) || !bytes.Contains(got, []byte(`"profile_checked":true`)) ||
		!maps.Equal(candidateFiles, storageFiles(t, pki)) {
		t.Fatal("unexpected candidate check or write")
	}
	lease, err := controlProfileLease(dir, false)
	if err != nil {
		t.Fatal("lease")
	}
	_, err = run("", check...)
	lease()
	if err == nil || !maps.Equal(before, storageFiles(t, dir)) {
		t.Fatal("preflight accepted a live profile or modified state")
	}
	if privatefile.WriteExclusive(filepath.Join(dir, "control.db-wal"), nil) != nil {
		t.Fatal("fixture WAL")
	}
	if got, err := run("", check...); err == nil || len(got) != 0 {
		t.Fatal("preflight ignored a WAL")
	}
}
