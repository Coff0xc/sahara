package model

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

func TestEnvironmentEvidence(t *testing.T) {
	flow := SimFlow{Kind: "business", Group: "manufacturing", Entry: "http", Code: "ok", Action: "inspect", Status: 200}
	if !flow.validResult() || strings.Contains(flow.Summary(), "self_") {
		t.Fatal("legacy preflight changed")
	}
	for _, language := range []string{"match", "mismatch", "unknown"} {
		for _, offset := range []string{"match", "mismatch", "unknown"} {
			flow.SelfLanguage, flow.SelfTime = language, offset
			summary := flow.Summary()
			digest := sha256.Sum256([]byte(summary))
			evidence := Evidence{Summary: summary, InputSHA256: hex.EncodeToString(digest[:])}
			if !flow.validResult() || !strings.HasSuffix(summary, " self_language "+language+" self_time "+offset) ||
				!flow.MatchesEvidence(evidence) {
				t.Fatalf("unable to verify declaration: %s", summary)
			}
			changed := flow
			changed.SelfLanguage, changed.SelfTime = "", ""
			if changed.MatchesEvidence(evidence) {
				t.Fatal("declaration removed after sealing")
			}
		}
	}
	for _, mutate := range []func(*SimFlow){
		func(f *SimFlow) { f.SelfLanguage = "" },
		func(f *SimFlow) { f.SelfTime = "" },
		func(f *SimFlow) { f.SelfLanguage = "zh-CN" },
		func(f *SimFlow) { f.SelfTime = "UTC" },
		func(f *SimFlow) { f.Kind = "" },
		func(f *SimFlow) { f.Entry = "mcp" },
		func(f *SimFlow) { f.Entry = "ssh" },
		func(f *SimFlow) { f.Action = "history" },
		func(f *SimFlow) { f.Action = "list" },
		func(f *SimFlow) { f.Action = "transition" },
		func(f *SimFlow) { f.Action = "workspace_create" },
		func(f *SimFlow) { f.Group = "" },
		func(f *SimFlow) { f.Replayed = true },
		func(f *SimFlow) { f.Status = 409; f.Code = "state_conflict" },
	} {
		invalid := flow
		mutate(&invalid)
		if invalid.validResult() || invalid.Summary() != "simflow invalid" {
			t.Fatal("accepted unsupported declaration")
		}
	}
}
