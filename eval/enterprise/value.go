package main

import (
	"encoding/json"
	"io"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
)

func runValue(in io.Reader, out io.Writer, _ time.Time) int {
	var req enterprise.ValueBatch
	if enterprise.ReadSyntheticBatch(in, &req) != nil || req.Source != "synthetic" {
		return 2
	}
	if req.Mode == "sample" || req.Mode == "demo" {
		if req.Events != nil || req.Format != "" || req.Regions != nil || req.LaborRate != 0 || !req.From.IsZero() || !req.Until.IsZero() || !req.Known.IsZero() {
			return 2
		}
		sample, err := enterprise.SyntheticValueBatch()
		if err != nil {
			return 2
		}
		if req.Mode == "sample" {
			if json.NewEncoder(out).Encode(sample) != nil {
				return 2
			}
			return 0
		}
		req = sample
	}
	report, err := enterprise.ReconcileValue(req)
	if err != nil || json.NewEncoder(out).Encode(report) != nil {
		return 2
	}
	return 0
}
