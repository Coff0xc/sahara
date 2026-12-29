package main

import (
	"encoding/json"
	"io"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
)

func runIdentity(in io.Reader, out io.Writer, _ time.Time) int {
	var req struct {
		enterprise.IdentityBatch
		Review *enterprise.IdentityReviewRequest `json:"review,omitempty"`
	}
	if enterprise.ReadSyntheticBatch(in, &req) != nil || req.Source != "synthetic" {
		return 2
	}
	batch := req.IdentityBatch
	if batch.Mode == "review" {
		if req.Review == nil {
			return 2
		}
		batch.Mode = "replay"
		report, err := enterprise.ReviewIdentityRead(batch, *req.Review)
		if err != nil || json.NewEncoder(out).Encode(report) != nil {
			return 2
		}
		return 0
	}
	if req.Review != nil {
		return 2
	}
	if batch.Mode == "sample" && batch.Format == "" && batch.Events == nil {
		if json.NewEncoder(out).Encode(enterprise.SyntheticIdentityBatch()) != nil {
			return 2
		}
		return 0
	}
	r, err := enterprise.ReplayIdentity(batch)
	if err != nil || json.NewEncoder(out).Encode(r) != nil {
		return 2
	}
	return 0
}
