package sensor

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Coff0xc/sahara/internal/bizsim"
)

const (
	mcpPageSize  = 16
	mcpMaxOffset = 4096
)

var (
	mcpRowID       = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,48}$`)
	mcpDispatchRef = regexp.MustCompile(`^OUT-[A-Za-z0-9_-]{20}$`)
)

// Presentation parameters never reach a reducer, receipt, or observation.
type mcpBusinessQuery struct {
	id, source, dispatch, version string
	after, limit                  int
}

func (q *mcpBusinessQuery) parse(args map[string]json.RawMessage, action string) bool {
	q.limit = mcpPageSize
	filters := 0
	for key, raw := range args {
		if string(raw) == "null" {
			return false
		}
		switch key {
		case "resource":
		case "id":
			if json.Unmarshal(raw, &q.id) != nil || !mcpRowID.MatchString(q.id) {
				return false
			}
			filters++
		case "source_id":
			if action != "list" || json.Unmarshal(raw, &q.source) != nil || !mcpRowID.MatchString(q.source) {
				return false
			}
			filters++
		case "dispatch_ref":
			if json.Unmarshal(raw, &q.dispatch) != nil || !mcpDispatchRef.MatchString(q.dispatch) {
				return false
			}
			filters++
		case "recipe_version":
			if action != "list" || json.Unmarshal(raw, &q.version) != nil || !receiptPattern.MatchString(q.version) {
				return false
			}
		case "after":
			if json.Unmarshal(raw, &q.after) != nil || q.after < 0 || q.after > mcpMaxOffset {
				return false
			}
		case "limit":
			if json.Unmarshal(raw, &q.limit) != nil || q.limit < 1 || q.limit > mcpPageSize {
				return false
			}
		default:
			return false
		}
	}
	return filters <= 1
}

type mcpBusinessView struct {
	businessReply
	Routes        []mcpBusinessRoute                  `json:"routes,omitempty"`
	RecipeVersion string                              `json:"recipe_version,omitempty"`
	Actions       map[string]map[string]mcpActionHint `json:"actions,omitempty"`
	Total         int                                 `json:"total"`
	NextAfter     int                                 `json:"next_after,omitempty"`
}

// Step is a zero-based reference, not a second copy of the entire recipe.
// Min/Max narrow the allowed quantity. Exact supplies per-record field values.
type mcpActionHint struct {
	Step      *int              `json:"step,omitempty"`
	Min       int               `json:"min,omitempty"`
	Max       int               `json:"max,omitempty"`
	Remaining *int              `json:"remaining,omitempty"`
	Exact     map[string]string `json:"exact,omitempty"`
	FieldMax  map[string]int    `json:"field_max,omitempty"`
	Rule      *mcpActionRule    `json:"rule,omitempty"`
}

// Hints only refine fields already declared on the selected step. Model
// inputs and the client cannot introduce a field or change its type.
func (hint *mcpActionHint) limitFields(row bizsim.Record, step bizsim.Step) {
	for _, field := range step.Fields {
		if len(field.Options) > 0 {
			continue
		}
		var exact string
		upper := field.Max
		switch step.From + "/" + field.Key {
		case "intake_review/verified_qty":
			exact = strconv.Itoa(row.Quantity)
		case "segregated/accepted_qty":
			exact = row.Fields["accepted"]
		case "completed/returned_qty":
			exact = row.Fields["loose"]
		case "frozen/counted_qty", "delayed/return_qty":
			done, _ := strconv.Atoi(row.Fields["processed"])
			exact = strconv.Itoa(row.Quantity - done)
		case "short/claim":
			exact = row.Fields["outstanding"]
		case "pending/referral":
			exact = row.Fields["unresolved"]
		case "counted/recovery_qty", "counted/loss_qty", "counted/retry_ok":
			if n, err := strconv.Atoi(row.Fields["balance"]); err == nil {
				upper = n
			}
		case "sorting/rejected_qty":
			if n, err := strconv.Atoi(row.Fields["recovery_qty"]); err == nil {
				upper = n
			}
		case "counted/second_grade":
			if n, err := strconv.Atoi(row.Fields["split_qty"]); err == nil {
				upper = n
			}
		case "computed/exclude_time":
			if n, err := strconv.Atoi(row.Fields["duration"]); err == nil {
				upper = n - 1
			}
		case "held/missing_points":
			upper = row.Quantity - 1
		case "transferred/shortage":
			upper = row.Quantity
		}
		if exact != "" {
			if hint.Exact == nil {
				hint.Exact = make(map[string]string)
			}
			hint.Exact[field.Key] = exact
		}
		if upper >= field.Min && upper < field.Max {
			if hint.FieldMax == nil {
				hint.FieldMax = make(map[string]int)
			}
			hint.FieldMax[field.Key] = upper
		}
	}
}

// Some steps draw down a separate balance while the primary progress counter
// stays unchanged. Only narrow a declared quantity step when its own counter
// is present. Historical records can predate these counters.
var mcpBalances = map[string]string{
	"short/followup": "outstanding", "pending/followup": "unresolved",
	"explaining/allocate": "unexplained", "counted/allocate": "balance_qty",
	"held/checkin": "locked", "counted/checkout": "balance_qty",
	"counted/rework": "part", "settling/stock": "balance_qty",
	"returned/stock": "to_fix", "blocked/clean": "locked",
	"repair/resolve": "to_repair", "relapse/resolve": "pending_again",
	"resync/handover": "gap_left", "disputed/resolve": "unconfirmed",
	"occupied/clean": "reclaimable", "occupied/ship": "dirty",
	"quarantine/resolve": "pending_clear", "tracing/stock": "missing_assets",
	"outage/resolve": "unresolved", "balancing/resolve": "outstanding",
	"resampling/stock": "missing_samples",
}

func (hint *mcpActionHint) limitQuantity(row bizsim.Record, step bizsim.Step) {
	if step.Max <= 0 {
		return
	}
	f := row.Fields
	left := row.Quantity
	if step.Partial {
		if n, err := strconv.Atoi(f["remaining"]); err == nil {
			left = min(left, n)
		}
		if step.Action == "handover" {
			if batch, err := strconv.Atoi(f["batch_limit"]); err == nil && batch > 0 {
				trips, _ := strconv.Atoi(f["trips"])
				// The residual must fit in the other trips of a 32-trip manifest.
				hint.Min = max(hint.Min, left-(31-trips)*batch)
				hint.Max = min(hint.Max, batch)
			}
			if window, err := strconv.Atoi(f["window_left"]); err == nil {
				hint.Max = min(hint.Max, window)
			}
		}
	} else {
		key := step.From + "/" + step.Action
		switch key {
		case "active/stock", "active/exception", "running/inspect":
			processed, _ := strconv.Atoi(f["processed"])
			left -= processed
		case "watch/reopen", "ready/rework":
			// These operations can affect at most the original quantity.
		default:
			n, err := strconv.Atoi(f[mcpBalances[key]])
			if err != nil {
				return
			}
			left = n
		}
	}
	hint.Max = min(left, hint.Max)
	hint.Remaining = &left
}

func mcpCurrentActions(row bizsim.Record, profile *mcpRecipe) map[string]mcpActionHint {
	hints := make(map[string]mcpActionHint, len(row.NextActions))
	if profile == nil {
		for _, action := range row.NextActions {
			rule, ok := mcpBusinessRules[legacyMCPGroup(row.Resource)][action]
			if !ok {
				continue
			}
			hint := mcpActionHint{Rule: &rule}
			if rule.QuantityLimit != "" {
				n, _ := strconv.Atoi(row.Fields[strings.TrimPrefix(rule.QuantityLimit, "fields.")])
				rule.QuantityMax = min(rule.QuantityMax, n)
				hint.Min, hint.Max, hint.Remaining = 1, rule.QuantityMax, &n
			}
			if action == "resolve" && (row.Fields["reason"] == "damage" || row.Fields["reason"] == "temperature") {
				rule.Values = []string{"return"}
			}
			if rule.Field == "vehicle" {
				rule.Values = nil
				for _, truck := range []string{"V1", "V2", "V3"} {
					free, _ := strconv.Atoi(row.Fields["free_"+strings.ToLower(truck)])
					if free >= row.Quantity {
						rule.Values = append(rule.Values, truck)
					}
				}
				if len(rule.Values) == 0 {
					continue
				}
			}
			hints[action] = hint
		}
		return hints
	}
	for i, step := range profile.Steps {
		if row.State != step.From || !slices.Contains(row.NextActions, step.Action) {
			continue
		}
		matches := true
		for key, required := range step.When {
			if v, ok := row.Fields[key]; !ok || v != required {
				matches = false
				break
			}
		}
		if !matches {
			continue
		}
		hint := mcpActionHint{Step: &i, Min: step.Min, Max: step.Max}
		hint.limitQuantity(row, step)
		if hint.Max < hint.Min {
			continue
		}
		hint.limitFields(row, step)
		hints[step.Action] = hint
	}
	return hints
}

// Keep hidden source IDs out of filters as well as the visible list,
// mutation receipt and history. Never edit maps shared with a receipt.
func (p mcpPublication) visibleRecord(r bizsim.Record) bizsim.Record {
	return visibleIndustryRecord(r, func(id string) bool {
		_, found := slices.BinarySearch(p.resources, id)
		return found
	})
}

func (p mcpPublication) businessView(cmd bizsim.Command, q mcpBusinessQuery, reply businessReply) any {
	if cmd.Action != "list" && cmd.Action != "history" {
		if reply.Record != nil {
			row := p.visibleRecord(*reply.Record)
			reply.Record = &row
		}
		return reply
	}
	view := mcpBusinessView{businessReply: reply, Routes: p.routes(cmd.Resource, reply.Routes)}
	include := func(r bizsim.Record) bool {
		if q.id != "" && r.ID != q.id || q.source != "" && r.Fields["source_id"] != q.source || q.dispatch != "" && r.Fields["dispatch_ref"] != q.dispatch {
			return false
		}
		view.Total++
		return view.Total > q.after && view.Total <= q.after+q.limit
	}
	view.History = nil
	for _, event := range reply.History {
		event.Record = p.visibleRecord(event.Record)
		if include(event.Record) {
			view.History = append(view.History, event)
		}
	}
	if cmd.Action == "list" {
		profile := mcpProfile(cmd.Resource)
		if profile != nil {
			view.RecipeVersion = profile.version
			if q.version != profile.version {
				view.Recipe = profile.Recipe
			}
		}
		view.Records = nil
		view.Actions = make(map[string]map[string]mcpActionHint)
		for _, record := range reply.Records {
			row := p.visibleRecord(record)
			if !include(row) {
				continue
			}
			hints := mcpCurrentActions(row, profile)
			row.NextActions = slices.DeleteFunc(slices.Clone(row.NextActions), func(action string) bool { _, ok := hints[action]; return !ok })
			view.Records = append(view.Records, row)
			view.Actions[row.ID] = hints
		}
		view.Progress = nil
		for _, progress := range reply.Progress {
			if _, visible := view.Actions[progress.SourceID]; visible && slices.ContainsFunc(view.Routes, func(edge mcpBusinessRoute) bool {
				return edge.From == bizsim.Canonical(cmd.Resource) && edge.To == progress.TargetResource
			}) {
				view.Progress = append(view.Progress, progress)
			}
		}
	}
	if view.Total > q.after+q.limit {
		view.NextAfter = q.after + q.limit
	}
	return view
}
