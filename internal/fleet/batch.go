package fleet

import (
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/config"
)

const (
	PlanFormat    = "sahara-fleet-plan-v1"
	BatchFormat   = "sahara-fleet-batch-v1"
	MaxBatchBytes = 2 << 20
	MaxNodes      = 20
)

var (
	ErrPlan  = errors.New("invalid fleet plan, check distinct IDs, recipients, labels, validity, HTTPS origin and CA")
	ErrBatch = errors.New("invalid fleet batch or mismatched device delivery")
)

type Target struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	Recipient string `json:"recipient"`
}

type Plan struct {
	Format  string   `json:"format"`
	Origin  string   `json:"origin"`
	CA      []byte   `json:"ca"`
	Minutes int      `json:"minutes"`
	Nodes   []Target `json:"nodes"`
}

func validTargets(nodes []Target) bool {
	if len(nodes) == 0 || len(nodes) > MaxNodes {
		return false
	}
	ids, recipients := map[string]bool{}, map[string]bool{}
	for _, item := range nodes {
		if !config.ValidNodeID(item.ID) || !ValidRecipient(item.Recipient) ||
			ids[item.ID] || recipients[item.Recipient] ||
			!utf8.ValidString(item.Label) || len(item.Label) == 0 || len(item.Label) > 64 ||
			strings.TrimSpace(item.Label) != item.Label {
			return false
		}
		for _, r := range item.Label {
			if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) || r == utf8.RuneError {
				return false
			}
		}
		ids[item.ID], recipients[item.Recipient] = true, true
	}
	return true
}

func (p Plan) Validate(now time.Time) error {
	if p.Format != PlanFormat || !ValidOrigin(p.Origin) || p.Minutes < 5 || p.Minutes > 1440 ||
		CheckCA(p.CA, now) != nil || CheckCA(p.CA, now.Add(time.Duration(p.Minutes)*time.Minute)) != nil ||
		!validTargets(p.Nodes) {
		return ErrPlan
	}
	return nil
}

type Delivery struct {
	Target
	SHA256 string `json:"sha256"`
	Bundle []byte `json:"bundle"`
}

type Batch struct {
	Format   string     `json:"format"`
	BatchID  string     `json:"batch_id"`
	Origin   string     `json:"origin"`
	CASHA256 string     `json:"ca_sha256"`
	CA       []byte     `json:"ca"`
	Created  int64      `json:"created"`
	Expires  int64      `json:"expires"`
	Nodes    []Delivery `json:"nodes"`
	Ticket   string     `json:"ticket"`
}

// Validate checks the archive without keys. Only the issuing control service
// can check Ticket and establish its connection to the saved device files.
func (b Batch) Validate() error {
	if b.Format != BatchFormat || !lowerHex(b.BatchID, 32) || !ValidOrigin(b.Origin) || !lowerHex(b.CASHA256, 64) ||
		len(b.CA) == 0 || len(b.CA) > MaxCABytes || b.CASHA256 != SHA256(b.CA) ||
		b.Created <= 0 || b.Expires <= b.Created || b.Expires-b.Created < 300 ||
		b.Expires-b.Created > int64(MaxValidity/time.Second) || (b.Expires-b.Created)%60 != 0 ||
		len(b.Ticket) < 64 || len(b.Ticket) > 128<<10 || len(b.Nodes) == 0 || len(b.Nodes) > MaxNodes {
		return ErrBatch
	}
	targets := make([]Target, 0, len(b.Nodes))
	for _, n := range b.Nodes {
		if len(n.Bundle) < 32 || len(n.Bundle) > MaxBundleBytes || SHA256(n.Bundle) != n.SHA256 {
			return ErrBatch
		}
		targets = append(targets, n.Target)
	}
	if !validTargets(targets) {
		return ErrBatch
	}
	if raw, err := json.Marshal(b); err != nil || len(raw) > MaxBatchBytes {
		return ErrBatch
	}
	return nil
}

func (b Batch) Match(plan Plan) bool {
	if b.Validate() != nil || plan.Format != PlanFormat || b.Origin != plan.Origin || b.CASHA256 != SHA256(plan.CA) ||
		len(b.Nodes) != len(plan.Nodes) || int64(plan.Minutes) != (b.Expires-b.Created)/60 {
		return false
	}
	for i, n := range b.Nodes {
		if plan.Nodes[i] != n.Target {
			return false
		}
	}
	return true
}

func (b Batch) Digest() string {
	data, err := json.Marshal(b)
	if err != nil {
		return ""
	}
	return SHA256(data)
}

type Status struct {
	BatchID string       `json:"batch_id"`
	Digest  string       `json:"digest"`
	State   string       `json:"state"`
	Nodes   []NodeStatus `json:"nodes"`
	Created int64        `json:"created"`
	Expires int64        `json:"expires"`
}

type NodeStatus struct {
	ID      string `json:"id"`
	State   string `json:"state"`
	Version int    `json:"version"`
}
