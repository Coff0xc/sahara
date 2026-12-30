package model

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/Coff0xc/sahara/internal/simflow"
)

// SimFlow is a sensor's simulated order result, never an authorization,
// delivery receipt, or signal of a real write. Keep object and request data out.
type SimFlow struct {
	Entry    string `json:"entry"`
	Kind     string `json:"kind,omitempty"`
	Action   string `json:"action"`
	Code     string `json:"code"`
	Status   int    `json:"status"`
	Replayed bool   `json:"replayed"`
}

// Only a returned order can identify the business type. Never infer it from
// a requested item, a client label, or an earlier event in the session.
func NewSimFlowResult(entry, action string, r simflow.Result) *SimFlow {
	s := NewSimFlow(entry, action, r.Code, r.Status, r.Replayed)
	if r.Order != nil && r.Status == 200 {
		switch {
		case strings.HasPrefix(r.Order.Item, "SKU-"):
			s.Kind = "stock"
		case strings.HasPrefix(r.Order.Item, "MNT-"):
			s.Kind = "maintenance"
		}
	}
	return s
}

func NewSimFlow(entry, action, code string, status int, replayed bool) *SimFlow {
	if !simAction(action) {
		action = "invalid"
	}
	return &SimFlow{Entry: entry, Action: action, Code: code, Status: status, Replayed: replayed}
}

func simAction(action string) bool {
	switch action {
	case "list", "create", "update", "confirm", "cancel", "history":
		return true
	}
	return false
}

func (s SimFlow) validResult() bool {
	write := simAction(s.Action) && s.Action != "list" && s.Action != "history"
	if !simAction(s.Action) && s.Action != "invalid" || s.Replayed && (!write || s.Status == 400 || s.Status == 429) {
		return false
	}
	if s.Kind != "" && (!write || s.Status != 200 || s.Kind != "stock" && s.Kind != "maintenance") {
		return false
	}
	switch s.Code {
	case "ok":
		return s.Status == 200 && s.Action != "invalid"
	case "invalid_scope", "invalid_command":
		return s.Status == 400
	case "order_not_found":
		return s.Status == 404 && write && s.Action != "create"
	case "insufficient_stock":
		return s.Status == 409 && (s.Action == "create" || s.Action == "update")
	case "revision_conflict", "state_conflict":
		return s.Status == 409 && write && s.Action != "create"
	case "request_conflict":
		return s.Status == 409 && write && !s.Replayed
	case "session_limit":
		return s.Status == 429 && s.Action != "invalid"
	case "order_limit":
		return s.Status == 429 && s.Action == "create"
	case "receipt_limit":
		return s.Status == 429 && write
	}
	return false
}

func (s SimFlow) validFor(o Observation) bool {
	if o.Respond || o.Passive || o.Evidence == "" || o.WorkflowEntry != "" ||
		o.Canary != "" || o.CredentialID != "" || o.CorrelationKey != "" || !s.validResult() {
		return false
	}
	switch s.Entry {
	case "http":
		return o.Transport == "http" && (o.Method == "POST" ||
			o.Method == "GET" && (s.Action == "list" || s.Action == "history" || s.Action == "invalid"))
	case "mcp":
		return o.Transport == "http" && o.Method == "POST"
	case "ssh":
		return o.Transport == "ssh" && o.Method == "SSH"
	}
	return false
}

// Summary is both the sealed summary and the only permitted digest input.
func (s SimFlow) Summary() string {
	if !s.validResult() || (s.Entry != "http" && s.Entry != "mcp" && s.Entry != "ssh") {
		return "simflow invalid"
	}
	summary := fmt.Sprintf("simflow %s %s %s %d replayed %t", s.Entry, s.Action, s.Code, s.Status, s.Replayed)
	if s.Kind != "" {
		summary += " " + s.Kind
	}
	return summary
}

// MatchesEvidence is called after node, event and transport authentication.
func (s SimFlow) MatchesEvidence(e Evidence) bool {
	if t := e.Terminal; t != nil && (!t.MetadataOnly || t.CWD != "" || t.Action != "command" ||
		t.EntryEligible || t.EntryShown || t.Continued) {
		return false
	}
	summary := s.Summary()
	hash := sha256.Sum256([]byte(summary))
	return e.Summary == summary && e.InputSHA256 == hex.EncodeToString(hash[:]) && len(e.Indicators) == 0
}
