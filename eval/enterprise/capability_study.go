package main

import (
	"encoding/json"
	"io"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/swarm"
)

type capabilityStudyRequest struct {
	Source       string                            `json:"source"`
	Mode         string                            `json:"mode"`
	Catalog      string                            `json:"catalog_sha256"`
	Registration string                            `json:"registration_sha256,omitempty"`
	Checks       []enterprise.CapabilityStudyCheck `json:"checks,omitempty"`
	Study        *enterprise.CapabilityStudy       `json:"study,omitempty"`
	Pin          string                            `json:"study_sha256,omitempty"`
	Slot         *int                              `json:"slot,omitempty"`
	Votes        *[]enterprise.CapabilityStudyVote `json:"votes,omitempty"`
}

// Regenerate all samples locally on every operation. Only the organizer sees
// the registration and the private key. The sheet is a separate closed type.
func runCapabilityStudy(in io.Reader, out io.Writer, _ time.Time) int {
	var req capabilityStudyRequest
	if enterprise.ReadSyntheticBatch(in, &req) != nil || req.Source != "synthetic" {
		return 2
	}
	c := buildCapabilityCatalog(swarm.Catalog)
	if !c.Baseline || req.Catalog != c.Digest {
		return 2
	}
	reg, err := enterprise.RegisterCapabilityStudy(c.Digest)
	if err != nil {
		return 2
	}
	code := 0
	var response any
	switch req.Mode {
	case "register":
		if req.Registration != "" || req.Checks != nil || req.Study != nil || req.Pin != "" || req.Slot != nil || req.Votes != nil {
			return 2
		}
		response = map[string]any{"private_for_organizer": true, "registration": reg, "registration_sha256": reg.SHA256(), "field_authorized": false}
		if !reg.Eligible {
			code = 1
		}
	case "prepare":
		if req.Study != nil || req.Pin != "" || req.Slot != nil || req.Votes != nil {
			return 2
		}
		study, pin, err := reg.Prepare(req.Registration, req.Checks)
		if err != nil {
			return 2
		}
		response = map[string]any{"private_for_organizer": true, "study": study, "study_sha256": pin, "field_authorized": false}
	case "sheet":
		if req.Registration != "" || req.Checks != nil || req.Study == nil || req.Slot == nil || req.Votes != nil {
			return 2
		}
		sheet, err := reg.Sheet(*req.Study, req.Pin, *req.Slot)
		if err != nil {
			return 2
		}
		response = sheet
	case "score":
		if req.Registration != "" || req.Checks != nil || req.Study == nil || req.Slot != nil || req.Votes == nil {
			return 2
		}
		report, err := reg.Score(*req.Study, req.Pin, *req.Votes)
		if err != nil {
			return 2
		}
		response = report
	default:
		return 2
	}
	if json.NewEncoder(out).Encode(response) != nil {
		return 2
	}
	return code
}
