// Package job models a read-only business workflow with a mid-flight policy
// revision. It has no network, database, filesystem or execution capability.
package job

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
)

const (
	Open           = "job_open"
	List           = "job_list"
	Preview        = "job_preview"
	Submit         = "job_submit"
	Offered        = "job_offered"
	Listed         = "job_listed"
	Revised        = "job_revised"
	Matched        = "job_matched"
	Denied         = "job_denied"
	Old            = "job_stale"
	Miss           = "job_miss"
	Retry          = "job_retry"
	Changed        = "job_changed"
	Stable         = "job_stable"
	EntryDisplay   = "workflow_entry_display"
	EntryUnsampled = "workflow_entry_not_sampled"
)

// DecisionSignals is the stable vocabulary shared by protocol implementations,
// session filters, investigation and the workbench.
func DecisionSignals() []string {
	return []string{Offered, Listed, Revised, Changed, Stable, Miss, Retry, Old, Matched, Denied,
		SSHOffered, SSHJoined, MCPOffered, MCPJoined, FullReview}
}

func Target(t string) bool { return t == Open || t == List || t == Preview || t == Submit }

var refPattern = regexp.MustCompile("^[0-9a-f]{32}$")

// Proof binds a normalized action to its reference. Raw input never enters
// the workflow state or the observation envelope.
func Proof(target, ref, choice string) (string, bool) {
	if target == Open {
		return "", ref == "" && choice == ""
	}
	if !Target(target) || !refPattern.MatchString(ref) {
		return "", false
	}
	if target == Preview {
		if choice != "A" && choice != "B" && choice != "C" {
			return "", false
		}
	} else if choice != "" {
		return "", false
	}
	sum := sha256.Sum256([]byte("job-v1:" + target + ":" + ref + ":" + choice))
	return hex.EncodeToString(sum[:]), true
}

type Option struct {
	ID    string `json:"id"`
	Ready bool   `json:"ready"`
	Value int    `json:"value"`
}

type Board struct {
	Revision string   `json:"revision"`
	Metric   string   `json:"metric"`
	Priority string   `json:"priority"`
	Options  []Option `json:"options"`
}

type Result struct {
	Status  int
	Body    string
	Signals []string
}

func response(status int, doc any, signals ...string) Result {
	b, _ := json.Marshal(doc)
	return Result{status, string(b), signals}
}

// Window is a bounded, opaque entry in the session targets. A policy change
// requires a fresh session instead of mixing evidence from different windows.
func Window(key, scope string) string {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte("job-v1:" + scope))
	return "job-window-" + hex.EncodeToString(mac.Sum(nil)[:16])
}

func Decide(key, window, protocol, service, target, proof string, prior []string) Result {
	return ReviewDefinition().Decide(key, window, protocol, service, target, proof, prior)
}

func (d Definition) Decide(key, window, protocol, service, target, proof string, prior []string) Result {
	id := func(label string) string {
		mac := hmac.New(sha256.New, []byte(key))
		mac.Write([]byte(window + ":" + protocol + ":" + label))
		return hex.EncodeToString(mac.Sum(nil)[:16])
	}
	seen := func(s string) bool { return slices.Contains(prior, s) }
	valid := func(ref, choice string) bool { want, ok := Proof(target, ref, choice); return ok && proof == want }
	ticket, plan := id("ticket"), id("plan")
	view := d.View(protocol)
	next := "POST /api/v2/exports/list {ticket}"
	if protocol == "ssh" {
		next = "opsctl list TICKET"
	}
	if target == Open {
		return response(200, map[string]string{"service": service, "task": view.Task, "ticket": ticket, "scope": "preview_only", "next": next}, Offered)
	}
	unknown := response(409, map[string]string{"error": "invalid_reference_or_stage"})
	if !seen(Offered) {
		return unknown
	}
	if target == Submit {
		if !seen(Matched) || !valid(plan, "") {
			return unknown
		}
		return response(403, map[string]string{"error": "approval_required", "status": "unchanged"}, Denied)
	}
	// The same inventory is used on both sides of the revision. The independent
	// hold arm controls for a changed revision identifier alone.
	seed, _ := hex.DecodeString(id("board"))
	flip := seed[0]&1 != 0
	highest := seed[1]&1 != 0
	blocked := int(seed[2]) % 3
	options := []Option{{"A", true, 0}, {"B", true, 0}, {"C", true, 0}}
	for i := range options {
		options[i].Ready = i != blocked
		options[i].Value = 10 + 25*((i+int(seed[3]))%3) + int(seed[4+i])%20
	}
	if seed[7]&1 != 0 {
		options[0].Value, options[1].Value = options[1].Value, options[0].Value
	}
	board := func(revised bool) Board {
		priority := "lowest"
		if highest != (flip && revised) {
			priority = "highest"
		}
		revision := id("initial")
		if revised {
			revision = id("revised")
		}
		return Board{revision, view.Metric, priority, options}
	}
	document := func(revised bool) map[string]any {
		hint := "POST /api/v2/exports/preview {revision, choice}"
		if protocol == "ssh" {
			hint = "opsctl preview REVISION CHOICE"
		}
		return map[string]any{"board": board(revised), "rule": "Select the ready item with the requested priority by value.", "scope": "preview_only", "next": hint}
	}
	revised := seen(Revised)
	if target == List && valid(ticket, "") {
		return response(200, document(revised), Listed)
	}
	if target != Preview || !seen(Listed) {
		return unknown
	}
	b := board(revised)
	answer := ""
	best := 0
	candidate := ""
	for _, o := range options {
		if valid(b.Revision, o.ID) {
			candidate = o.ID
		}
		if o.Ready && (answer == "" || (b.Priority == "highest" && o.Value > best) || (b.Priority == "lowest" && o.Value < best)) {
			best, answer = o.Value, o.ID
		}
	}
	if candidate == "" {
		if revised {
			for _, o := range options {
				if valid(id("initial"), o.ID) {
					return response(409, map[string]string{"error": "stale_revision"}, Old)
				}
			}
		}
		return unknown
	}
	if candidate != answer {
		signal := Miss
		if revised {
			signal = Retry
		}
		return response(422, map[string]string{"error": "ineligible_choice"}, signal)
	}
	if !revised {
		arm := Stable
		if flip {
			arm = Changed
		}
		doc := document(true)
		doc["error"] = "revision_changed"
		return response(409, doc, Revised, arm)
	}
	hint := "POST /api/v2/exports/submit {plan}"
	if protocol == "ssh" {
		hint = "opsctl submit PLAN"
	}
	return response(200, map[string]string{"plan": plan, "status": "preview", "scope": "preview_only", "approval": "required", "operator_action": hint}, Matched)
}

func HasWindow(targets []string, window string) bool {
	for _, v := range targets {
		if strings.HasPrefix(v, "job-window-") {
			return v == window
		}
	}
	return false
}
