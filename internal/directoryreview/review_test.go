package directoryreview

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
)

const (
	testIssuer = "https://directory.example.invalid"
	testClient = "fixture-private-client"
	testSub    = "SUB-synthetic-a"
	testEntry  = "cccccccc-aaaa-48ab-b111-123456789abc"
	rowA       = `{"entry_uuid":"` + testEntry + `","sub":"` + testSub + `","enabled":true,"expires_at":"never"}`
	rowB       = `{"entry_uuid":"88888888-aaaa-4aeb-8000-000000000002","sub":"SUB-synthetic-b","enabled":true,"expires_at":"never"}`
)

var instant = time.Date(2030, 2, 15, 13, 10, 0, 0, time.UTC)

func reference(data []byte) string {
	d := sha256.Sum256(data)
	return hex.EncodeToString(d[:])
}

func document(rows ...string) []byte {
	return []byte(`{"format":"` + SourceFormat + `","source":"ad","captured_at":"2030-02-15T13:09:00Z","issuer":"` + testIssuer + `","client_id":"` + testClient + `","rows":[` + strings.Join(rows, ",") + `]}`)
}

func fixture(t *testing.T) Scope {
	t.Helper()
	dir, err := privatefile.MkdirTemp(t.TempDir(), "sahara-review-")
	if err != nil {
		t.Fatal("prepare test directory")
	}
	s := Scope{Registry: operator.Registry{StateDir: dir, AuditKey: strings.Repeat("key", 16)}, Issuer: testIssuer, ClientID: testClient, MaxAge: time.Hour}
	for id, subject := range map[string]string{"staff-one": testSub, "staff-two": "SUB-synthetic-b"} {
		_, err := s.Registry.Apply(t.Context(), operator.Mutation{
			Action: "enroll", ID: id, Role: operator.Analyst, Lifetime: 2 * time.Hour,
			Identity: operator.Identity{Issuer: testIssuer, ClientID: testClient, Subject: subject},
		}, instant.Add(-time.Hour))
		if err != nil {
			t.Fatal("synthetic enrollment")
		}
	}
	return s
}

func TestDirectoryReviewCoverage(t *testing.T) {
	scope := fixture(t)
	review := func(rows ...string) Report {
		t.Helper()
		raw := document(rows...)
		report := scope.Evaluate(t.Context(), raw, reference(raw), instant)
		if !report.Compared || !report.DigestMatched {
			t.Fatal("no comparison", report.Reason)
		}
		body, err := json.Marshal(report)
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{"staff-one", "staff-two", testEntry, testIssuer, testClient, testSub, "SUB-synthetic", scope.Registry.AuditKey} {
			if bytes.Contains(body, []byte(secret)) {
				t.Fatal("private data in aggregate response")
			}
		}
		return report
	}
	if r := review(rowA, rowB); r.Status != "matched" || r.Clear != 2 || len(r.Details) != 0 {
		t.Fatal("clean snapshot")
	}
	expired := strings.Replace(rowB, "never", "2030-02-15T13:10:00Z", 1)
	disabled := strings.Replace(rowA, "true", "false", 1)
	if r := review(disabled, expired); r.Status != "review_required" || r.Expired != 1 || r.Disabled != 1 ||
		len(r.Details) != 2 || r.Details[0].ID != "staff-one" || r.Details[1].Revision != 1 {
		t.Fatal("disabled and expired grants")
	}
	if r := review(disabled, strings.Replace(expired, "true", "false", 1)); r.Expired != 1 || r.Disabled != 2 || r.Unambiguous != 2 || r.Clear != 0 {
		t.Fatal("both conditions must survive on the same entry")
	}
	if r := review(strings.Replace(rowA, "true", "null", 1), strings.Replace(rowB, "never", "unknown", 1)); r.UnknownStatus != 2 || r.Status != "unknown" || r.Disabled != 0 {
		t.Fatal("unknown converted to active or disabled")
	}
	if r := review(rowB); r.Status != "unknown" || r.Missing != 1 || r.Details[0].Row != 0 {
		t.Fatal("omission")
	}
	if r := review(); r.Missing != 2 || r.Status != "unknown" {
		t.Fatal("empty coverage")
	}
	if r := review(strings.Replace(rowA, testSub, strings.ToLower(testSub), 1), rowB); r.UnmatchedRows != 1 || r.Missing != 1 || r.Status != "unknown" {
		t.Fatal("case-sensitive subject")
	}
	for _, b := range []string{rowA, strings.Replace(rowB, "SUB-synthetic-b", testSub, 1), strings.Replace(rowB, "88888888-aaaa-4aeb-8000-000000000002", strings.ToUpper(testEntry), 1)} {
		if r := review(disabled, b); r.Status != "unknown" || r.DuplicateRows != 2 || r.Disabled != 0 || r.Clear != 0 {
			t.Fatal("ambiguous join classified a grant")
		}
	}
	if _, err := scope.Registry.Apply(t.Context(), operator.Mutation{Action: "suspend", ID: "staff-one", Revision: 1}, instant); err != nil {
		t.Fatal("synthetic suspension")
	}
	if r := review(rowA, rowB); r.InactiveOIDC != 1 || r.ActiveOIDC != 1 || r.UnmatchedRows != 1 || r.Details[0].ID != "" || r.Status != "unknown" {
		t.Fatal("inactive grant linked without authority")
	}
}

func TestDirectoryReviewFreshnessAndAuthority(t *testing.T) {
	s := fixture(t)
	wanted := document(rowA, rowB)
	input := bytes.Replace(wanted, []byte(`"ad"`), []byte(`"ldap"`), 1)
	if r := s.Evaluate(t.Context(), input, reference(wanted), instant); r.Reason != "digest_mismatch" || r.Compared {
		t.Fatal("wrong independent checksum")
	}
	review := func(data []byte, at time.Time) Report { return s.Evaluate(t.Context(), data, reference(data), at) }
	if r := review(input, instant); r.Source != "ldap" || r.Status != "matched" || r.Finish(instant.Add(59*time.Minute)).Reason != "time_changed" {
		t.Fatal("freshness boundary")
	}
	if r := review(input, instant.Add(-2*time.Minute)); r.Reason != "future_snapshot" || r.Compared {
		t.Fatal("future snapshot")
	}
	if r := review(input, instant.Add(59*time.Minute)); r.Reason != "stale_snapshot" || r.Compared {
		t.Fatal("stale snapshot")
	}
	if r := review(document(strings.Replace(rowA, "never", "2030-02-15T13:10:01Z", 1), rowB), instant); r.Status != "matched" || r.Finish(instant.Add(time.Second)).Status != "unknown" {
		t.Fatal("directory expiry during comparison")
	}
	for _, name := range []string{testIssuer, testClient} {
		if r := review(bytes.Replace(input, []byte(name), []byte(name+"-other"), 1), instant); r.Reason != "provider_mismatch" || r.Compared {
			t.Fatal("wrong provider scope")
		}
	}
	s.Registry.AuditKey = strings.Repeat("wrong", 12)
	if r := review(input, instant); r.Status != "unknown" || r.Compared {
		t.Fatal("invalid local record authentication")
	}
}

func TestDirectoryReviewExactContract(t *testing.T) {
	raw := document(rowA)
	for _, pair := range [][2]string{
		{`"source"`, `"source":"ad","source"`}, {`"issuer"`, `"Issuer"`},
		{`"sub"`, `"subject"`}, {`"sub"`, `"sub":"other","sub"`},
		{testIssuer, "http://directory.example.invalid"}, {testIssuer, "https://"},
		{`"enabled":true,`, ``}, {`"enabled":true`, `"enabled":"true"`},
		{testEntry, "00000000-0000-0000-0000-000000000000"}, {testSub, ""}, {testSub, "trailing "},
		{testSub, strings.Repeat("X", 256)}, {"never", "never "}, {"never", "2030-01-33T10:30:00Z"},
		{"2030-02-15T13:09:00Z", "2030-02-15T13:09:00+00:00"},
		{"2030-02-15T13:09:00Z", "2030-02-15T13:09:00.0Z"},
		{`"sub"`, `"password":"unexpected","sub"`}, {`"sub"`, `"email":"unexpected","sub"`},
		{`"rows"`, `"users"`}, {`"ad"`, `"csv"`}, {SourceFormat, "future"},
	} {
		bad := bytes.Replace(raw, []byte(pair[0]), []byte(pair[1]), 1)
		if _, err := parse(bad); err == nil {
			t.Fatal("invalid contract accepted", pair[0])
		}
	}
	for _, bad := range [][]byte{nil, append(raw, '0'), bytes.Repeat([]byte(" "), MaxInput+1),
		document(strings.Repeat(rowA+",", operator.MaxUsers) + rowA), append([]byte{0xff}, raw...)} {
		if _, err := parse(bad); err == nil {
			t.Fatal("input boundary not enforced")
		}
	}
}
