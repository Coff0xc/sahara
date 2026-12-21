package trialreport

import (
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

func TestVerifyReportRecomputesTheScenarioSnapshotDigest(t *testing.T) {
	key := []byte(strings.Repeat("r", 32))
	report, err := SelfTest(time.Now().UTC(), "scenario-digest-test", key)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyReport(report, key); err != nil {
		t.Fatalf("self-test report did not verify: %v", err)
	}
	manifest := report.Payload["manifest"].(map[string]any)
	manifest["scenario_sha256"] = trialprotocol.HashHex([]byte("different scenario"))
	resigned, err := evidence.SignReport(key, report.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyReport(resigned, key); err == nil {
		t.Fatal("report with a mismatched scenario snapshot digest verified")
	}
}
