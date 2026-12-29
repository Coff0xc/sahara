package main

import (
	"encoding/json"
	"io"
	"time"

	"github.com/Coff0xc/sahara/internal/federation"
)

func runRegion(in io.Reader, out io.Writer, now time.Time) int {
	v, err := federation.Decode(in)
	if err != nil {
		return 2
	}
	report, err := v.Review(now)
	if err != nil || json.NewEncoder(out).Encode(report) != nil {
		return 2
	}
	if report.Status == "blocked" {
		return 1
	}
	return 0
}
