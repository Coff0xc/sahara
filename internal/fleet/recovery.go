package fleet

import (
	"encoding/json"
	"time"
)

const (
	WitnessFormat    = "sahara-fleet-audit-witness-v1"
	WitnessLifetime  = 72 * time.Hour
	MaxRecoveryBytes = MaxBatchBytes + (32 << 10)
)

// Witness is held off the controller. It contains an authenticated position,
// never a node credential. The independent custodian must pin its digest.
type Witness struct {
	Format   string `json:"format"`
	Batch    string `json:"batch_sha256"`
	Sequence int64  `json:"sequence"`
	Hash     string `json:"audit_hash"`
	Issued   int64  `json:"issued"`
}

func (w Witness) Valid(b Batch, now time.Time) bool {
	return w.Format == WitnessFormat && w.Batch == b.Digest() && w.Sequence > 0 && lowerHex(w.Hash, 64) &&
		w.Issued >= b.Created && w.Issued <= now.Unix() && now.Unix()-w.Issued < int64(WitnessLifetime/time.Second)
}

func (w Witness) Digest() string {
	raw, _ := json.Marshal(w)
	return SHA256(raw)
}

type Recovery struct {
	Batch       Batch   `json:"batch"`
	Witness     Witness `json:"witness"`
	ID          string  `json:"id"`
	Source      string  `json:"source_sha256"`
	Archive     string  `json:"archive_sha256"`
	Destination string  `json:"destination_sha256"`
	Phase       string  `json:"phase"`
	Ticket      string  `json:"ticket"`
	Delivery    string  `json:"delivery_sha256"`
}

func (r Recovery) Valid(now time.Time) bool {
	if !r.Witness.Valid(r.Batch, now) || !lowerHex(r.Source, 64) || !lowerHex(r.Archive, 64) || !lowerHex(r.Destination, 64) {
		return false
	}
	switch r.Phase {
	case "prepare":
		return r.Ticket == "" && r.Delivery == ""
	case "commit":
		return len(r.Ticket) > 64 && len(r.Ticket) <= 4096 && lowerHex(r.Delivery, 64) && r.Delivery != r.Source
	case "check":
		return r.Ticket == "" && lowerHex(r.Delivery, 64) && r.Delivery != r.Source
	}
	return false
}

// A fresh, inactive candidate token is returned exclusively over the existing
// administrator TLS channel. Never marshal this response to a log or CLI.
type RecoveryReply struct {
	State    string `json:"state"`
	ID       string `json:"id"`
	Version  int    `json:"version"`
	Delivery string `json:"delivery_sha256"`
	Token    string `json:"candidate,omitempty"`
	Ticket   string `json:"ticket,omitempty"`
}
