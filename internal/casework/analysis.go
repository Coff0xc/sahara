package casework

import (
	"bytes"
	"encoding/hex"
)

// AnalysisReport is the allowlisted, payload-free interchange between an
// external analyst, a custodian and a case manifest. It does not approve
// release or change the vault's independent local review decision.
type AnalysisReport struct {
	Format  string `json:"format"`
	ID      string `json:"report_id"`
	Case    string `json:"case_id"`
	Event   string `json:"event_id"`
	Analyst string `json:"analyst_id"`
	Sample  string `json:"sample_sha256"`
	At      int64  `json:"analyzed_unix_ms"`
	Result  string `json:"result"`
}

func (a AnalysisReport) Valid() bool {
	h, err := hex.DecodeString(a.Sample)
	return a.Format == "sahara-static-analysis-v1" && ValidID(a.ID) && ValidID(a.Case) && ValidID(a.Event) && ValidID(a.Analyst) &&
		a.At > 0 && err == nil && len(h) == 32 && hex.EncodeToString(h) == a.Sample &&
		(a.Result == "benign" || a.Result == "suspicious" || a.Result == "inconclusive")
}

func ParseAnalysis(raw []byte) (AnalysisReport, error) {
	var a AnalysisReport
	if len(raw) > 4096 || readExact(bytes.NewReader(raw), &a) != nil || !a.Valid() {
		return AnalysisReport{}, errSource
	}
	return a, nil
}
