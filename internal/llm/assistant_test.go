package llm

import (
	"strings"
	"testing"
)

func TestAssistantClosedInput(t *testing.T) {
	allowed := []string{"node-status", "site-health"}
	req := AssistantRequest{Phase: "synthesize", Question: "检查心跳", Language: "zh", Skills: allowed,
		Facts: []AssistantFact{{"node-status", "nodes=12 online=8"}, {"site-health", "offline=4"}}}
	if !req.valid(allowed) || !citedNumbers("8 online", allowed[:1], req.Facts) {
		t.Fatal("valid report rejected")
	}
	for _, answer := range []string{"4 offline", "80% online", "8.1", "１２"} {
		if citedNumbers(answer, allowed[:1], req.Facts) {
			t.Errorf("uncited quantity %s", answer)
		}
	}
	for _, bad := range []string{"offline=4 offline=5", "offline=-1", "offline=1.5", "offline=0\nraw", "offline=example", "unknown=9", "nodes=5", "offline=0  ready=1"} {
		req.Facts[1].Summary = bad
		if req.valid(allowed) {
			t.Errorf("accepted invalid summary %q", bad)
		}
	}
	req.Facts = nil
	req.Phase = "plan"
	if !req.valid(allowed) || req.valid(allowed[:1]) {
		t.Fatal("wrong role check")
	}
	for _, bad := range []string{"", strings.Repeat("长", 301), "Bearer example", "https://example.invalid", "api_key=example", "contact@example.invalid", "a\x00b"} {
		req.Question = bad
		if req.valid(allowed) {
			t.Errorf("accepted invalid question %q", bad)
		}
	}
	if assistantSelection([]string{"node-status", "node-status"}, allowed, 4) ||
		assistantSelection([]string{"source-containment"}, []string{"source-containment"}, 4) {
		t.Fatal("duplicate or unsupported skill accepted")
	}
}
