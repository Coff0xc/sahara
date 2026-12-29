package factbench

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// Envelope uses the same canonical report bytes in the CLI and control plane.
// The digest identifies a replay. It does not attest to any external observation.
type Envelope struct {
	ReportSHA256 string `json:"report_sha256"`
	Report       Report `json:"report"`
}

func Seal(report Report) (Envelope, error) {
	raw, err := json.Marshal(report)
	if err != nil {
		return Envelope{}, err
	}
	digest := sha256.Sum256(raw)
	return Envelope{ReportSHA256: hex.EncodeToString(digest[:]), Report: report}, nil
}
