package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
)

func labOutput(out io.Writer, kind string, data any, err error, status int) int {
	if err != nil {
		data = nil
		status = 2
		if errors.Is(err, enterprise.ErrPolicy) {
			status = 1
		}
	}
	if json.NewEncoder(out).Encode(map[string]any{"format": "sahara-" + kind + "-lab-v1",
		"field_authorized": false, "human_acceptance": false, "external_model": false, "result": data}) != nil {
		return 2
	}
	return status
}

func openMaterial(ctx context.Context, args []string, now time.Time) (*enterprise.DraftLab, error) {
	b, err := enterprise.ParseBinding(args[1])
	if err != nil {
		return nil, err
	}
	return enterprise.OpenDraftLab(ctx, args[2], b, now)
}

func runDraft(args []string, in io.Reader, out io.Writer, now time.Time) int {
	if len(args) < 3 || len(args) > 4 {
		return 2
	}
	action := args[0]
	limit := 100
	switch action {
	case "model":
		if len(args) == 4 {
			n, err := strconv.Atoi(args[3])
			if err != nil || n < 1 || n > 100 || strconv.Itoa(n) != args[3] {
				return 2
			}
			limit = n
		}
	case "generate", "fixture", "queue":
		if len(args) != 3 {
			return 2
		}
	case "approve", "reject", "revise", "inspect", "replay":
		if len(args) != 4 {
			return 2
		}
	default:
		return 2
	}
	ctx := context.Background()
	lab, err := openMaterial(ctx, args, now)
	if err != nil {
		return labOutput(out, "draft", nil, err, 2)
	}
	defer lab.Close()
	var result any
	switch action {
	case "model":
		result, err = lab.ProposeLocalLimit(ctx, now, limit, rankLocal)
	case "queue":
		result, err = lab.DraftQueue(ctx, now)
	case "generate", "fixture":
		var selector enterprise.DraftSelector
		if action == "fixture" {
			selector = func(_ context.Context, p enterprise.DraftPrompt) ([]byte, error) {
				purpose := "summary"
				if p.Reference%3 == 0 {
					purpose = "cross_check"
				}
				return json.Marshal(enterprise.DraftChoice{DraftPrompt: p, Purpose: purpose})
			}
		}
		result, err = lab.Propose(ctx, now, selector)
	default:
		var edit enterprise.DraftEdit
		if action == "revise" && enterprise.Decode(in, &edit) != nil {
			return 2
		}
		result, err = lab.ReviewDraft(ctx, now, action, args[3], edit)
	}
	return labOutput(out, "draft", result, err, 0)
}
