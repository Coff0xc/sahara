package main

import (
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/atomicview"
	"github.com/Coff0xc/sahara/internal/bizsim"
)

//go:embed preview.html
var page string

//go:embed preview.js
var script string

//go:embed preview.css
var style string

type frame struct {
	Record  bizsim.Record  `json:"record"`
	Command bizsim.Command `json:"command"`
	Next    map[string]int `json:"next"`
}

// Build a finite set of branches with the actual reducers. Each sibling sees
// the same immutable workspace snapshot, never a real ledger or HTTP session.
func simulate(resource string) ([]frame, error) {
	if p, ok := bizsim.Profile(resource); ok {
		return simulateRecipe(p)
	}
	start := bizsim.Command{Action: "create", Quantity: 12}
	switch bizsim.Canonical(resource) {
	case "hospitality-room-inventory":
		start.Quantity = 2
	case "gov-service-requests", "hospitality-service-desk":
		start.Quantity = 1
	}
	var frames []frame
	var visit func(bizsim.Workspace, bizsim.Command, []string) (int, error)
	visit = func(w bizsim.Workspace, cmd bizsim.Command, path []string) (int, error) {
		i := len(frames)
		if i >= 64 {
			return 0, errors.New("preview exceeds branch budget")
		}
		cmd.Resource = resource
		cmd.RequestID = fmt.Sprintf("preview-%d", i)
		result := w.Apply(bizsim.Scene{}, time.Unix(0, 0), cmd)
		if result.Status != 200 || result.Record == nil {
			return 0, fmt.Errorf("sample %s failed (%s)", cmd.Action, result.Code)
		}
		row := *result.Record
		next := map[string]int{}
		frames = append(frames, frame{row, cmd, next})
		for _, action := range row.NextActions {
			follow := bizsim.Command{ID: row.ID, Revision: row.Revision, Action: action}
			// Limit loops in the offline replay, without changing live permissions.
			if (action == "exception" || action == "extend") && slices.Contains(path, action) {
				continue
			}
			switch action {
			case "inspect":
				follow.Fields = map[string]string{"defects": "2"}
			case "reinspect":
				follow.Fields = map[string]string{"recovered": "1"}
			case "ship":
				follow.Quantity = 5
				if slices.Contains(path, "ship") {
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
			j, err := visit(w, follow, append(path, action))
			if err != nil {
				return 0, err
			}
			next[action] = j
		}
		return i, nil
	}
	_, err := visit(bizsim.Workspace{}, start, nil)
	return frames, err
}

// The first declared options provide a reproducible example, not a command
// template for the live board. Every edge must pass Workspace.Apply, including
// the recipe's extra checks. Skip unavailable sample paths and bound loops.
func simulateRecipe(p bizsim.Recipe) ([]frame, error) {
	var frames []frame
	var visit func(bizsim.Workspace, bizsim.Record, []int) map[string]int
	visit = func(w bizsim.Workspace, row bizsim.Record, path []int) map[string]int {
		next := map[string]int{}
		for index, s := range p.Steps {
			if len(frames) >= 64 || len(path) >= 16 {
				break
			}
			// After rework the same mandatory transition may be needed
			// again. Do not take the optional return branch twice.
			if s.From != row.State || (len(row.NextActions) > 1 && slices.Contains(path, index)) || row.ID != "" && !slices.Contains(row.NextActions, s.Action) {
				continue
			}
			match := true
			for key, value := range s.When {
				if v, ok := row.Fields[key]; !ok || v != value {
					match = false
					break
				}
			}
			if !match {
				continue
			}
			cmd := bizsim.Command{Resource: p.Resource, Action: s.Action, ID: row.ID, Revision: row.Revision,
				RequestID: fmt.Sprintf("preview-%d", len(frames)), Quantity: s.Min, Fields: map[string]string{}}
			if s.Action == "create" {
				cmd.Quantity = max(s.Min, min(3, s.Max, p.Capacity))
			}
			if s.Partial {
				done, _ := strconv.Atoi(row.Fields["processed"])
				cmd.Quantity = min(s.Max, row.Quantity-done)
				if limit, _ := strconv.Atoi(row.Fields["batch_limit"]); limit > 0 {
					cmd.Quantity = min(limit, cmd.Quantity)
				}
			}
			for _, f := range s.Fields {
				v := strconv.Itoa(f.Min)
				if len(f.Options) > 0 {
					v = f.Options[0]
				} else if f.Key == "restock" && p.Resource == "supply-returns" {
					v = strconv.Itoa(row.Quantity)
				} else if f.Key == "confirmed" && row.Fields["balance_qty"] != "" {
					v = row.Fields["balance_qty"]
				} else if f.Key == "confirmed" && row.Fields["net"] != "" {
					v = row.Fields["net"]
				}
				cmd.Fields[f.Key] = v
			}
			branch := w
			result := branch.Apply(bizsim.Scene{}, time.Unix(0, 0), cmd)
			if result.Status != 200 || result.Record == nil {
				continue
			}
			i := len(frames)
			next[cmd.Action] = i
			frames = append(frames, frame{*result.Record, cmd, nil})
			follow := visit(branch, *result.Record, append(path, index))
			frames[i].Next = follow
		}
		return next
	}
	visit(bizsim.Workspace{}, bizsim.Record{}, nil)
	if len(frames) == 0 {
		return nil, errors.New("no valid recipe sample")
	}
	return frames, nil
}

func hash(code string) string {
	sum := sha256.Sum256([]byte(strings.ReplaceAll(code, "\r\n", "\n")))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}

func preview(view atomicview.View) ([]byte, error) {
	frames, err := simulate(view.Resource())
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(frames)
	if err != nil {
		return nil, err
	}
	// No component bytes are interpolated into code. JSON is generated solely
	// by the local engine from built-in sample commands and escaped by Marshal.
	js := atomicview.JS + "\nconst steps = " + string(data) + ";\n" + script
	css := style + "\n" + atomicview.CSS
	document := strings.NewReplacer("/*SCRIPT*/", js, "/*STYLE*/", css, "<!--CARD-->", view.Template(), "<!--SOURCE-->", html.EscapeString(string(view.JSON())),
		"SCRIPT_HASH", hash(js), "STYLE_HASH", hash(css)).Replace(page)
	return []byte(document), nil
}
