// Package trialverify validates exported Sahara trial reports without opening
// the controller database. It still requires the deployment audit key because
// report and controller-receipt signatures are keyed.
package trialverify

import (
	"errors"
	"fmt"

	"github.com/Coff0xc/sahara/internal/trialreport"
)

const MaxReportBytes = 64 << 20

// VerifyJSON validates one exported trial report, including the report HMAC,
// adapter signatures, controller receipts, artifact bindings, and paired-arm
// structure.
func VerifyJSON(document, auditKey []byte) error {
	if len(document) == 0 || len(document) > MaxReportBytes {
		return errors.New("trial report is empty or exceeds 64 MiB")
	}
	if len(auditKey) < 32 {
		return errors.New("trial audit key must contain at least 32 bytes")
	}
	report, err := trialreport.DecodeSignedReport(document)
	if err != nil {
		return errors.New("trial report JSON is invalid")
	}
	if err := trialreport.VerifyReport(report, auditKey); err != nil {
		return fmt.Errorf("trial report verification failed: %w", err)
	}
	return nil
}
