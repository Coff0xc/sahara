package trial

import (
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/evidence"
)

func TestSelfTestProducesVerifiablePairedFixture(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	report, err := SelfTest(time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC), "test", key)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyReport(report, key); err != nil {
		t.Fatal(err)
	}
	if report.Payload["format"] != Format {
		t.Fatalf("unexpected report format: %v", report.Payload["format"])
	}
	if err := VerifyReport(report, []byte("abcdef0123456789abcdef0123456789")); err == nil {
		t.Fatal("report verified with the wrong audit key")
	}
}

func TestTrialVerifierChecksSignedEventChainAfterReportSignature(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	report, err := SelfTest(time.Now().UTC(), "test", key)
	if err != nil {
		t.Fatal(err)
	}
	events := report.Payload["events"].([]any)
	first := events[0].(map[string]any)
	first["action"] = "forged_action"
	resigned, err := evidence.SignReport(key, report.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyReport(resigned, key); err == nil {
		t.Fatal("tampered event passed its adapter signature check")
	}
}

func TestTrialReportHMACDetectsPayloadChanges(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	report, err := SelfTest(time.Now().UTC(), "test", key)
	if err != nil {
		t.Fatal(err)
	}
	report.Payload["interpretation"] = "changed"
	if err := VerifyReport(report, key); err == nil {
		t.Fatal("modified report passed HMAC verification")
	}
}

func TestTrialVerifierRejectsReplayedEventNonce(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	report, err := SelfTest(time.Now().UTC(), "test", key)
	if err != nil {
		t.Fatal(err)
	}
	events := report.Payload["events"].([]any)
	first := events[0].(map[string]any)
	second := events[1].(map[string]any)
	second["nonce"] = first["nonce"]
	resigned, err := evidence.SignReport(key, report.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyReport(resigned, key); err == nil {
		t.Fatal("duplicate event nonce passed verification")
	}
}
