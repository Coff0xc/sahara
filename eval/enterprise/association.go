package main

import (
	"encoding/json"
	"io"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
)

func runAssociation(in io.Reader, out io.Writer, _ time.Time) int {
	var req struct {
		Source string                        `json:"source"`
		Mode   string                        `json:"mode"`
		Trials []enterprise.AssociationTrial `json:"trials"`
	}
	if enterprise.ReadSyntheticBatch(in, &req) != nil || req.Source != "synthetic" {
		return 2
	}
	switch req.Mode {
	case "demo":
		if req.Trials != nil {
			return 2
		}
		for i, v := range []string{"missing", "confirmed", "repeated", "bad_revision", "lost_origin", "late_before", "late_after", "expired", "withdrawn"} {
			req.Trials = append(req.Trials, enterprise.AssociationTrial{Slot: i + 1, Template: "artifact-search", Route: "http_ssh", Variant: v, SameSource: i%2 == 0})
		}
	case "replay":
		if len(req.Trials) < 1 || len(req.Trials) > 64 {
			return 2
		}
	default:
		return 2
	}
	lab, err := enterprise.NewAssociationLaboratory()
	if err != nil {
		return 2
	}
	type row struct {
		Slot int                        `json:"slot"`
		Edge enterprise.AssociationEdge `json:"edge"`
	}
	seen := map[int]bool{}
	rows := []row{}
	for _, t := range req.Trials {
		if seen[t.Slot] {
			return 2
		}
		seen[t.Slot] = true
		e, err := lab.Reconcile(t)
		if err != nil {
			return 2
		}
		rows = append(rows, row{t.Slot, e})
	}
	if json.NewEncoder(out).Encode(map[string]any{"source": "synthetic", "clock": "simulated", "field_authorized": false, "rows": rows}) != nil {
		return 2
	}
	return 0
}
