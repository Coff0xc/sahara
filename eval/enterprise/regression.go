package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/enterprise"
)

func runRegression(args []string, in io.Reader, out io.Writer) int {
	ctx := context.Background()
	if len(args) == 1 && args[0] == "freeze" {
		_, site, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return 2
		}
		_, review, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return 2
		}
		baseline, err := enterprise.FreezeRegression(ctx, site, review)
		if err != nil || json.NewEncoder(out).Encode(baseline) != nil {
			return 2
		}
		return 0
	}
	if len(args) != 4 || args[0] != "verify" || len(args[1]) != 64 || len(args[2]) != 64 || len(args[3]) != 64 {
		return 2
	}
	site, err := hex.DecodeString(args[2])
	if err != nil || hex.EncodeToString(site) != args[2] {
		return 2
	}
	reviewer, err := hex.DecodeString(args[3])
	if err != nil || hex.EncodeToString(reviewer) != args[3] {
		return 2
	}
	raw, err := io.ReadAll(io.LimitReader(in, (1<<20)+1))
	var baseline enterprise.RegressionBaseline
	if err != nil || enterprise.Decode(bytes.NewReader(raw), &baseline) != nil {
		return 2
	}
	var tree any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&tree) != nil {
		return 2
	}
	got, err := canonical.Marshal(tree)
	want, e := canonical.Marshal(baseline)
	if err != nil || e != nil || !bytes.Equal(got, want) {
		return 2
	}
	trust := enterprise.RegressionTrust{PlanSHA: args[1], Site: site, Reviewer: reviewer}
	report, err := enterprise.CheckRegression(ctx, baseline, trust, enterprise.RegressionClock(), nil)
	if err != nil || json.NewEncoder(out).Encode(report) != nil {
		return 2
	}
	if !report.Pass {
		return 1
	}
	return 0
}
