package model

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"

	"github.com/Coff0xc/sahara/internal/bizsim"
	"github.com/Coff0xc/sahara/internal/simflow"
	"github.com/Coff0xc/sahara/internal/swarm"
)

// SimFlow is the sensor's pre-commit projection or an earlier receipt. Neither
// proves delivery or final ledger state. Never include order or workspace IDs.
type SimFlow struct {
	// Local handoff from evidence admission to post-commit confirmation.
	// Never part of the observation, retained projection or digest.
	AdmittedEvent string `json:"-"`
	Entry         string `json:"entry"`
	Kind          string `json:"kind,omitempty"`
	Group         string `json:"group,omitempty"`
	SelfLanguage  string `json:"self_language,omitempty"`
	SelfTime      string `json:"self_time,omitempty"`
	ReceiptState  string `json:"receipt_state,omitempty"`
	Action        string `json:"action"`
	Code          string `json:"code"`
	Status        int    `json:"status"`
	Replayed      bool   `json:"replayed"`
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

// NewBusinessResult projects only closed labels. In particular, never copy
// arbitrary action names, reducer diagnostics, record IDs or input fields.
func NewBusinessResult(action string, r bizsim.Result) *SimFlow {
	if !businessAction(action) || intakeEvidence(action) {
		action = "transition"
	}
	code := r.Code
	switch r.Status {
	case 400:
		code = "invalid_command"
	case 409:
		switch code {
		case "request_conflict", "revision_conflict":
		case "state_conflict":
			// A recipe can reject a new object due to a conflict with
			// other records, before this object has a state of its own.
			if action == "create" {
				code = "rule_conflict"
			}
		default:
			code = "rule_conflict"
		}
	}
	s := &SimFlow{Entry: "http", Kind: "business", Action: action, Code: code, Status: r.Status, Replayed: r.Replayed}
	// Only the compiled, published resource can classify a business
	// observation. Catalog discovery and failures without a resource
	// contribute no industry label.
	if bizsim.Registered(r.Resource) {
		if item, ok := swarm.Lookup(r.Resource); ok {
			s.Group = swarm.SceneGroup(item)
			if s.Group != "" {
				s.Action = projectIntakeAction(action, r)
			}
		}
	}
	return s
}

// These are evidence labels only, never commands. An ordinary inspection
// after a review can retain the old fields, so require the exact revision
// that wrote the review result on a scene-generated intake.
func projectIntakeAction(action string, r bizsim.Result) string {
	row := r.Record
	if row == nil || !r.Simulated || r.Status != 200 || r.Code != "ok" || r.Replayed ||
		row.Revision < 2 || row.FlowVersion < 1 || row.Fields["review_revision"] != strconv.Itoa(row.Revision) ||
		row.Resource != bizsim.Canonical(r.Resource) || !strings.HasPrefix(row.ID, "SIM-") {
		return action
	}
	version, err := strconv.Atoi(row.Fields["scene_version"])
	if err != nil || version <= 0 {
		return action
	}
	if _, ok := bizsim.ProfileSummary(row.Resource); !ok {
		return action
	}
	switch {
	case action == "inspect" && row.Fields["review_status"] == "通过" && row.Quantity > 0 &&
		row.Fields["verified_qty"] == strconv.Itoa(row.Quantity) &&
		row.State != "" && !strings.HasPrefix(row.State, "intake_"):
		return "intake_review"
	case action == "exception" && row.Fields["review_status"] == "隔离" && row.State == "intake_hold" &&
		row.Fields["review_issue"] != "":
		return "intake_hold"
	case action == "resolve" && row.Fields["review_status"] == "已纠正" && row.State == "intake_review" &&
		row.Fields["review_issue"] != "" && row.Fields["review_remedy"] != "":
		return "intake_remedy"
	}
	return action
}

func intakeEvidence(action string) bool {
	return action == "intake_review" || action == "intake_hold" || action == "intake_remedy"
}

func businessAction(action string) bool {
	switch action {
	case "list", "history", "create", "transition", "inspect", "rework", "reinspect", "stock", "ship",
		"allocate", "depart", "handover", "sign", "exception", "resolve", "assign", "checkin", "extend",
		"checkout", "clean", "cancel", "escalate", "followup", "reopen":
		return true
	}
	return intakeEvidence(action)
}

func (s SimFlow) validBusinessResult() bool {
	if s.Entry != "http" && s.Entry != "mcp" || s.ReceiptState != "" || !businessAction(s.Action) {
		return false
	}
	switch s.Group {
	case "", "manufacturing", "logistics", "hospitality", "support", "commerce", "operations":
	default:
		return false
	}
	if intakeEvidence(s.Action) {
		return s.Group != "" && s.Status == 200 && s.Code == "ok" && !s.Replayed
	}
	write := s.Action != "list" && s.Action != "history"
	if s.Replayed && (!write || s.Status == 400 || s.Status == 429 || s.Code == "workspace_unavailable" || s.Code == "request_conflict") {
		return false
	}
	switch s.Code {
	case "ok":
		return s.Status == 200
	case "invalid_command":
		return s.Status == 400
	case "workspace_unavailable":
		return s.Status == 404
	case "record_not_found":
		return s.Status == 404 && write && s.Action != "create"
	case "revision_conflict", "state_conflict":
		return s.Status == 409 && write && s.Action != "create"
	case "request_conflict", "rule_conflict":
		return s.Status == 409 && write
	case "session_limit":
		return s.Status == 429
	case "receipt_limit", "record_limit":
		return s.Status == 429 && write
	}
	return false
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
	if !s.validEnvironment() {
		return false
	}
	if s.Kind == "business" {
		return s.validBusinessResult()
	}
	if s.Group != "" || !simAction(s.Action) && s.Action != "invalid" {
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
		if s.Kind == "business" {
			read := s.Action == "list" || s.Action == "history"
			return o.Transport == "http" && (read && o.Method == "GET" || !read && o.Method == "POST")
		}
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
	if s.Group != "" {
		summary += " " + s.Group
	}
	if s.ReceiptState != "" {
		summary += " " + s.ReceiptState
	}
	return summary + s.environmentSuffix()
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
