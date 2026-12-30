package main

import (
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/Coff0xc/sahara/internal/bizsim"
)

// Each branch uses its own snapshot. Keep only paths whose last record
// really has no further actions. A failed example, cycle or budget limit
// must never present a still-active record as a completed transaction.
func simulate(resource string) ([]frame, error) {
	p, profile := bizsim.Profile(resource)
	var frames []frame
	visits := map[string]int{}
	remaining := 256
	var visit func(bizsim.Workspace, bizsim.Record, int) map[string]int
	visit = func(w bizsim.Workspace, row bizsim.Record, depth int) map[string]int {
		next := map[string]int{}
		actions := row.NextActions
		if row.ID == "" {
			actions = []string{"create"}
		}
		for _, action := range actions {
			if len(frames) >= 64 || depth >= 16 || remaining <= 0 {
				break
			}
			key := row.State + "/" + action
			var cmd bizsim.Command
			limit := 2
			if profile {
				step, found := sampleStep(p, row, action)
				if !found {
					continue
				}
				if step.Partial {
					limit = 4
				}
				cmd = sampleRecipeCommand(p, row, step)
			} else {
				if action == "exception" || action == "extend" {
					limit = 1
				}
				cmd = sampleLegacyCommand(resource, row, action)
			}
			if visits[key] >= limit || (visits[key] > 0 && len(next) > 0) {
				continue
			}
			i := len(frames)
			cmd.RequestID = fmt.Sprintf("preview-%d", i)
			branch := w
			remaining--
			result := branch.Apply(bizsim.Scene{}, time.Unix(0, 0), cmd)
			if result.Status != 200 || result.Record == nil {
				continue
			}
			frames = append(frames, frame{*result.Record, cmd, nil})
			visits[key]++
			follow := visit(branch, *result.Record, depth+1)
			visits[key]--
			if len(follow) == 0 && len(result.Record.NextActions) > 0 {
				frames = frames[:i]
				continue
			}
			frames[i].Next = follow
			next[action] = i
		}
		return next
	}
	visit(bizsim.Workspace{}, bizsim.Record{}, 0)
	if len(frames) < 2 {
		return nil, errors.New("no complete example available for this resource")
	}
	return frames, nil
}

func sampleStep(p bizsim.Recipe, row bizsim.Record, action string) (bizsim.Step, bool) {
steps:
	for _, s := range p.Steps {
		if s.From != row.State || s.Action != action {
			continue
		}
		for key, value := range s.When {
			if v, ok := row.Fields[key]; !ok || v != value {
				continue steps
			}
		}
		return s, true
	}
	return bizsim.Step{}, false
}

func sampleLegacyCommand(resource string, row bizsim.Record, action string) bizsim.Command {
	follow := bizsim.Command{Resource: resource, ID: row.ID, Revision: row.Revision, Action: action}
	if action == "create" {
		follow.Quantity = 12
		switch bizsim.Canonical(resource) {
		case "hospitality-room-inventory":
			follow.Quantity = 2
		case "gov-service-requests", "hospitality-service-desk":
			follow.Quantity = 1
		}
	}
	switch action {
	case "inspect":
		follow.Fields = map[string]string{"defects": "2"}
	case "reinspect":
		follow.Fields = map[string]string{"recovered": "1"}
	case "ship":
		follow.Quantity = 5
		if row.Fields["shipped"] != "0" {
			follow.Quantity = 6
		}
	case "allocate":
		follow.Fields = map[string]string{"vehicle": "V1"}
	case "exception":
		follow.Fields = map[string]string{"reason": "delay"}
	case "resolve":
		if row.State == "exception" {
			follow.Fields = map[string]string{"decision": "resume"}
		}
	}

	return follow
}

// Use only fixed synthetic parameters and already derived record fields.
// The real reducer enforces the same checks as on the business page.
func sampleRecipeCommand(p bizsim.Recipe, row bizsim.Record, s bizsim.Step) bizsim.Command {
	cmd := bizsim.Command{Resource: p.Resource, Action: s.Action, ID: row.ID, Revision: row.Revision,
		Quantity: s.Min, Fields: map[string]string{}}
	if s.Action == "create" {
		cmd.Quantity = max(s.Min, min(3, s.Max, p.Capacity))
	}
	if s.Partial {
		done, _ := strconv.Atoi(row.Fields["processed"])
		cmd.Quantity = min(s.Max, row.Quantity-done)
		for _, limitKey := range []string{"batch_limit", "batch_max", "clear", "usable"} {
			if limit, _ := strconv.Atoi(row.Fields[limitKey]); limit > 0 {
				cmd.Quantity = min(limit, cmd.Quantity)
			}
		}
	}
	for _, f := range s.Fields {
		v := strconv.Itoa(f.Min)
		if len(f.Options) > 0 {
			v = f.Options[0]
			if f.Key == "crew" && row.State == "waiting" && len(f.Options) > 1 && v == row.Fields["crew"] {
				v = f.Options[1]
			}
		} else if f.Key == "stock_count" && (p.Resource == "supply-replenishment" || p.Resource == "supply-allocation") {
			v = strconv.Itoa(row.Quantity)
		} else if f.Key == "space" && p.Resource == "backup-compression" {
			v = strconv.Itoa(f.Max)
		} else if f.Key == "isolated_boxes" && row.Fields["other_boxes"] != "" {
			v = row.Fields["other_boxes"]
		} else if f.Key == "recount" && row.Fields["usable"] != "" {
			done, _ := strconv.Atoi(row.Fields["processed"])
			v = strconv.Itoa(row.Quantity - done)
		} else if f.Key == "restock" && p.Resource == "supply-returns" {
			v = strconv.Itoa(row.Quantity)
		} else if f.Key == "confirmed" && row.Fields["balance_qty"] != "" {
			v = row.Fields["balance_qty"]
		} else if f.Key == "confirmed" && row.Fields["net"] != "" {
			v = row.Fields["net"]
		}
		cmd.Fields[f.Key] = v
	}

	return cmd
}
