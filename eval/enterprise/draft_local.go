package main

import (
	"context"
	"fmt"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/llm"
)

// IDs are removed by AdviceInput.providerInput. Neither dates, prices, names,
// scope bindings nor free text enter the model's input. The renderer alone
// supplies actual field values from the approved local calendar.
func rankLocal(ctx context.Context, m enterprise.DraftModel, timeout time.Duration, p *enterprise.DraftPrompt, options []string) (string, error) {
	if !m.Enabled || m.Port < 1 || m.Port > 65535 || len(options) < 2 {
		return "", enterprise.ErrPolicy
	}
	var request llm.AdviceInput
	if p == nil {
		request = remediationRequest(options)
	} else {
		if p.Industry != "software" || (p.Template != "purchase-review" && p.Template != "artifact-search") ||
			(p.Language != "zh-CN" && p.Language != "en") || options[0] != "summary" || options[1] != "cross_check" || len(options) != 2 {
			return "", enterprise.ErrDraft
		}
		request = llm.AdviceInput{Version: llm.AdviceVersion, Purpose: "scenario",
			Facts:      []llm.AdviceFact{{ID: "source", Kind: "calendar", State: "reviewed"}, {ID: "version", Kind: "revision", State: "observed"}},
			Candidates: []llm.AdviceCandidate{{ID: "summary", Kind: "retain_verified", Facts: []string{"source"}}, {ID: "cross_check", Kind: "review_handoff", Facts: []string{"source", "version"}}}}
		if p.Template == "purchase-review" {
			request.Facts[1].Kind = "handoff"
			request.Candidates[1].Kind = "review_calendar"
		}
	}
	reply, err := llm.Advise(ctx, request, llm.AdviceConfig{Model: m.Name, Timeout: timeout, Endpoint: fmt.Sprintf("http://127.0.0.1:%d/v1/chat/completions", m.Port)})
	if err != nil {
		return "", err
	}
	if reply.Source != "model" || len(reply.Ranked) != len(options) {
		if reply.Reason == "timeout" {
			return "", context.DeadlineExceeded
		}
		return "", enterprise.ErrDraft
	}
	return reply.Ranked[0].ID, nil
}
