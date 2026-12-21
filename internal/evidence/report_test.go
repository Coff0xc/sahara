package evidence

import "testing"

func TestSignedReportFormatsUseSeparateDomains(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	investigation, err := SignReport(key, map[string]any{"format": "sahara-investigation-v1", "value": "same"})
	if err != nil || !VerifyReport(key, investigation) {
		t.Fatalf("investigation signature failed: %v", err)
	}
	trial, err := SignReport(key, map[string]any{"format": "sahara-trial-v1", "value": "same"})
	if err != nil || !VerifyReport(key, trial) {
		t.Fatalf("trial signature failed: %v", err)
	}
	if investigation.Signature == trial.Signature {
		t.Fatal("different report domains produced the same signature")
	}
	if _, err := SignReport(key, map[string]any{"format": "unknown-report-v1"}); err == nil {
		t.Fatal("unsupported report format was signed")
	}
}
