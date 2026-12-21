package trialverify_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/trialreport"
	"github.com/Coff0xc/sahara/pkg/trialverify"
)

func TestVerifyJSONAcceptsOnlyAnIntactReport(t *testing.T) {
	key := []byte(strings.Repeat("v", 32))
	report, err := trialreport.SelfTest(time.Now().UTC(), "verify-test", key)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if err := trialverify.VerifyJSON(raw, key); err != nil {
		t.Fatalf("valid report rejected: %v", err)
	}
	if err := trialverify.VerifyJSON(raw, []byte(strings.Repeat("x", 32))); err == nil {
		t.Fatal("report verified with the wrong audit key")
	}
	if err := trialverify.VerifyJSON(append(raw, []byte(" {}")...), key); err == nil {
		t.Fatal("report with trailing JSON verified")
	}
}

func TestVerifyJSONRejectsDuplicateSignedFields(t *testing.T) {
	key := []byte(strings.Repeat("v", 32))
	report, err := trialreport.SelfTest(time.Now().UTC(), "verify-duplicate-test", key)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	const format = `"format":"sahara-trial-v1"`
	if !strings.Contains(string(raw), format) {
		t.Fatalf("serialized report did not contain the expected format member: %s", raw)
	}
	ambiguous := strings.Replace(string(raw), format, format+","+format, 1)
	if err := trialverify.VerifyJSON([]byte(ambiguous), key); err == nil {
		t.Fatal("report with duplicate signed fields verified")
	}
}
