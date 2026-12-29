package store

import "errors"

// EvidenceAdmissionWindow is an opt-in admission policy, independent of
// Fernet decryption and existing retained event acknowledgements.
type EvidenceAdmissionWindow struct {
	NotBefore float64
	NotAfter  float64
}

var ErrEvidenceAdmissionWindow = errors.New("evidence outside configured admission window")

func (w EvidenceAdmissionWindow) Allows(observedAt float64) bool {
	if w.NotBefore == 0 && w.NotAfter == 0 {
		return true
	}
	return observedAt >= w.NotBefore && observedAt <= w.NotAfter
}
