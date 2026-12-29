package main

import (
	"context"
	"encoding/json"
	"io"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/llm"
)

// Reuse the broker's local candidate contract with no endpoint. Opaque
// references and the maintenance action catalogue stay in the local adapter.
func remediationRequest(options []string) llm.AdviceInput {
	request := llm.AdviceInput{Version: llm.AdviceVersion, Purpose: "consistency"}
	kinds := map[string]string{"retry_sync": "check_event_gap", "rebuild_index": "compare_revision", "activate_package": "compare_revision"}
	for _, option := range options {
		ref := "fact-" + option
		request.Facts = append(request.Facts, llm.AdviceFact{ID: ref, Kind: "revision", State: "missing"})
		request.Candidates = append(request.Candidates, llm.AdviceCandidate{ID: option, Kind: kinds[option], Facts: []string{ref}})
	}
	return request
}

func localCandidates(ctx context.Context, options []string) ([]byte, error) {
	reply, err := llm.Advise(ctx, remediationRequest(options), llm.AdviceConfig{})
	if err != nil || len(reply.Ranked) == 0 {
		return nil, enterprise.ErrDraft
	}
	return json.Marshal(map[string]string{"action": reply.Ranked[0].ID})
}

func runRemediation(args []string, _ io.Reader, out io.Writer, now time.Time) int {
	if len(args) != 4 {
		return 2
	}
	switch args[0] {
	case "preview", "preview-fixture", "preview-model", "apply", "manual":
	default:
		return 2
	}
	ctx := context.Background()
	lab, err := openMaterial(ctx, args, now)
	if err != nil {
		return labOutput(out, "remediation", nil, err, 2)
	}
	defer lab.Close()
	if args[0] == "preview-model" {
		result, err := lab.PreviewLocalRemediation(ctx, now, args[3], rankLocal)
		return labOutput(out, "remediation", result, err, 0)
	}
	if args[0] == "preview" || args[0] == "preview-fixture" {
		var selector enterprise.RemediationSelector
		if args[0] == "preview-fixture" {
			selector = localCandidates
		}
		result, err := lab.PreviewRemediation(ctx, now, args[3], selector)
		return labOutput(out, "remediation", result, err, 0)
	}
	receipt, err := lab.ApplyRemediation(ctx, now, args[3], args[0] == "manual")
	status := 1
	if receipt.Result == "applied" || receipt.Result == "duplicate" {
		status = 0
	}
	return labOutput(out, "remediation", receipt, err, status)
}
