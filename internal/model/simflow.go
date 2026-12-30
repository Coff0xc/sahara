package model

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/Coff0xc/sahara/internal/simflow"
)

// SimFlow is the sensor's pre-commit projection or an earlier receipt. Neither
// proves delivery or final ledger state. Never include order or workspace IDs.
type SimFlow struct {
	Entry        string `json:"entry"`
	Kind         string `json:"kind,omitempty"`
	ReceiptState string `json:"receipt_state,omitempty"`
	Action       string `json:"action"`
	Code         string `json:"code"`
	Status       int    `json:"status"`
	Replayed     bool   `json:"replayed"`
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
		// Only receipt has two successful outcomes. Keep a closed label, never
		// the requested quantity, price, or a copy of the order.
		if action == "receive" && (r.Order.State == "partially_received" || r.Order.State == "received") {
			s.ReceiptState = r.Order.State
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

func workspaceAction(action string) bool {
	return action == "workspace_create" || action == "workspace_open" || action == "workspace_leave"
}

func simAction(action string) bool {
	switch action {
	case "list", "create", "update", "confirm", "cancel", "history",
		"dispatch", "receive", "return", "settle", "start", "complete":
		return true
	}
	return workspaceAction(action)
}

func (s SimFlow) validResult() bool {
	if !simAction(s.Action) && s.Action != "invalid" {
		return false
	}
	workspace := workspaceAction(s.Action)
	write := !workspace && s.Action != "invalid" && s.Action != "list" && s.Action != "history"
	if s.Replayed && (!write || s.Status == 400 || s.Status == 429 || s.Code == "workspace_unavailable") {
		return false
	}
	if s.Action == "receive" && s.Status == 200 {
		if s.ReceiptState != "partially_received" && s.ReceiptState != "received" {
			return false
		}
	} else if s.ReceiptState != "" {
		return false
	}
	if s.Kind != "" && (!write || s.Status != 200 || s.Kind != "stock" && s.Kind != "maintenance") {
		return false
	}
	switch s.Code {
	case "ok":
		if s.Status != 200 || workspace || s.Action == "invalid" {
			return false
		}
		switch s.Action {
		case "dispatch", "receive", "return", "settle":
			return s.Kind == "stock"
		case "start", "complete":
			return s.Kind == "maintenance"
		}
		return true // Legacy writes may lack a kind.
	case "workspace_created":
		return s.Status == 200 && s.Action == "workspace_create"
	case "workspace_opened":
		return s.Status == 200 && s.Action == "workspace_open"
	case "workspace_left":
		return s.Status == 200 && s.Action == "workspace_leave"
	case "workspace_disabled":
		return s.Status == 403 && workspace
	case "workspace_attached":
		return s.Status == 409 && (s.Action == "workspace_create" || s.Action == "workspace_open")
	case "workspace_detached":
		return s.Status == 409 && s.Action == "workspace_leave"
	case "workspace_unavailable":
		return s.Status == 404 && (!workspace || s.Action == "workspace_open")
	case "workspace_limit":
		return s.Status == 429 && s.Action == "workspace_create"
	case "invalid_scope":
		return s.Status == 400 && !workspace
	case "invalid_command":
		return s.Status == 400
	case "order_not_found":
		return s.Status == 404 && write && s.Action != "create"
	case "insufficient_stock":
		return s.Status == 409 && (s.Action == "create" || s.Action == "update")
	case "insufficient_transit":
		return s.Status == 409 && s.Action == "receive"
	case "revision_conflict", "state_conflict":
		return s.Status == 409 && write && s.Action != "create"
	case "request_conflict":
		return s.Status == 409 && write && !s.Replayed
	case "session_limit":
		return s.Status == 429 && !workspace && s.Action != "invalid"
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
	if s.ReceiptState != "" {
		summary += " " + s.ReceiptState
	}
	return summary
}

// MatchesEvidence is called after node, event and transport authentication.
func (s SimFlow) MatchesEvidence(e Evidence) bool {
	if (s.Entry == "ssh") != (e.Terminal != nil) {
		return false
	}
	if t := e.Terminal; t != nil {
		exit := map[int]int{200: 0, 400: 2, 409: 3, 403: 4, 404: 5, 429: 6}
		if !t.MetadataOnly || t.CWD != "" || t.Action != "command" || t.EntryEligible || t.EntryShown ||
			t.Continued || t.OutputTruncated || t.InputRejected != (s.Status == 400) || t.ExitStatus != exit[s.Status] {
			return false
		}
	}
	summary := s.Summary()
	if summary == "simflow invalid" {
		return false
	}
	hash := sha256.Sum256([]byte(summary))
	return e.Summary == summary && e.InputSHA256 == hex.EncodeToString(hash[:]) && len(e.Indicators) == 0
}
