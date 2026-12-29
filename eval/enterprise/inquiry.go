package main

import (
	"encoding/json"
	"io"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/federation"
)

func runInquiry(in io.Reader, out io.Writer, _ time.Time) int {
	var req struct {
		Source      string   `json:"source"`
		Mode        string   `json:"mode"`
		Comparisons []string `json:"comparisons"`
	}
	if enterprise.ReadSyntheticBatch(in, &req) != nil || req.Source != "synthetic" {
		return 2
	}
	switch req.Mode {
	case "demo":
		if req.Comparisons != nil {
			return 2
		}
		req.Comparisons = []string{"complete", "shared_exit", "changed_address", "shared_account", "clock_skew", "missing", "withdrawn", "denied", "handoff_revoked"}
	case "compare":
		if len(req.Comparisons) < 1 || len(req.Comparisons) > 32 {
			return 2
		}
	default:
		return 2
	}
	lab, err := federation.NewInquiryLab()
	if err != nil {
		return 2
	}
	type comparison struct {
		Variant string                   `json:"variant"`
		Review  federation.InquiryResult `json:"review"`
	}
	cases := make([]comparison, 0, len(req.Comparisons))
	for i, v := range req.Comparisons {
		review, err := lab.Review(i+1, v)
		if err != nil {
			return 2
		}
		cases = append(cases, comparison{v, review})
	}
	if json.NewEncoder(out).Encode(map[string]any{"format": "sahara-synthetic-inquiry-v1", "field_authorized": false, "comparisons": cases}) != nil {
		return 2
	}
	return 0
}
