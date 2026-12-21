package trial

import (
	"time"

	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/trialreport"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
)

const Format = trialreport.Format

type Manifest = trialprotocol.Manifest
type Evidence = trialprotocol.Evidence
type Event = trialprotocol.Event
type Receipt = trialprotocol.Receipt
type Enrollment = trialprotocol.Enrollment
type Provision = trialprotocol.Provision
type Session = trialprotocol.Session
type ArmResult = trialreport.ArmResult
type Payload = trialreport.Payload

func SelfTest(now time.Time, build string, auditKey []byte) (evidence.SignedReport, error) {
	return trialreport.SelfTest(now, build, auditKey)
}

func VerifyReport(report evidence.SignedReport, auditKey []byte) error {
	return trialreport.VerifyReport(report, auditKey)
}

func summarize(events []Event) map[string]ArmResult {
	return trialreport.Summarize(events)
}

func validateArmTimeline(events []Event) error {
	return trialreport.ValidateArmTimeline(events)
}

func signPayload(payload Payload, auditKey []byte) (evidence.SignedReport, error) {
	return trialreport.SignPayload(payload, auditKey)
}

func decodeSignedReport(raw []byte) (evidence.SignedReport, error) {
	return trialreport.DecodeSignedReport(raw)
}

func decodePayload(report evidence.SignedReport) (Payload, error) {
	return trialreport.PayloadFromReport(report)
}
