package main

import (
	"context"
	"io"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/llm"
)

// No model provider, endpoint, local feed or external identifiers.
func localFairReview(ctx context.Context, t enterprise.FairTask) (string, error) {
	r, err := llm.ReviewActivity(ctx, []llm.ReviewEvent{{ID: "synthetic", Created: float64(t.ReceivedMS) / 1000, Signals: t.Signals}}, "", nil, llm.AdviceConfig{})
	if err != nil || len(r.Tasks) == 0 {
		return "", enterprise.ErrFairness
	}
	return r.Tasks[0], nil
}

func runFairness(args []string, in io.Reader, out io.Writer, now time.Time) int {
	if len(args) != 1 {
		return 2
	}
	req, err := enterprise.ReadFairRequest(in)
	if err != nil {
		return labOutput(out, "fairness", nil, err, 2)
	}
	ctx := context.Background()
	if req.Action == "exercise" || req.Action == "exercise-paced" {
		x, err := enterprise.ExerciseFairness(ctx, args[0], localFairReview, req.Action == "exercise-paced")
		code := 0
		if !x.Met {
			code = 1
		}
		return labOutput(out, "fairness", x, err, code)
	}
	q, err := enterprise.OpenFairQueue(ctx, args[0], *req.Scope, req.Limits)
	if err != nil {
		return labOutput(out, "fairness", nil, err, 2)
	}
	defer q.Close()
	switch req.Action {
	case "change":
		err = q.Change(ctx, *req.Rule, req.Mode, req.Note)
	case "ingest":
		err = q.Ingest(ctx, *req.Window, req.Samples, now)
	case "tick":
		err = q.Tick(ctx, now, localFairReview)
	case "resolve":
		err = q.Resolve(ctx, *req.Resolution)
	}
	if err != nil {
		return labOutput(out, "fairness", nil, err, 2)
	}
	status, err := q.Status(ctx, now)
	code := 0
	if len(status.Manual) > 0 {
		code = 1
	}
	return labOutput(out, "fairness", status, err, code)
}
