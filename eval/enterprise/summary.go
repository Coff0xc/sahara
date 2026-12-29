package main

import (
	"encoding/json"
	"io"
	"time"

	"github.com/Coff0xc/sahara/internal/analytics"
	"github.com/Coff0xc/sahara/internal/federation"
)

// Trust and expected coverage are independent of the report stream. Never
// print a submitted field, local path or invalid signature on refusal.
func runSummary(args []string, in io.Reader, out io.Writer, now time.Time) int {
	if len(args) != 2 {
		return 2
	}
	if args[0] == "demo" {
		return summaryDemo(args[1], out, now)
	}
	pins, err := analytics.ReadTrust(args[0])
	if err != nil {
		return 2
	}
	window, err := federation.ReadSummaryWindow(args[1])
	if err != nil {
		return 2
	}
	signed, err := federation.ReadSignedSummaries(in)
	if err != nil {
		return 2
	}
	review, err := federation.ReviewSummaries(window, signed, pins, now)
	if err != nil {
		return 1
	}
	if json.NewEncoder(out).Encode(review) != nil {
		return 2
	}
	for _, r := range review.Sites {
		if r.Status == "conflict" {
			return 1
		}
	}
	return 0
}
