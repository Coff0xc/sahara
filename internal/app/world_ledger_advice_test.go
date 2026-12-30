package app

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/llm"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/world"
)

func TestWorldLedgerAdviceCLI(t *testing.T) {
	ctx := t.Context()
	root, err := privatefile.MkdirTemp(t.TempDir(), "purchase-advice-")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "state")
	spec := world.LedgerSpec{Version: world.LedgerVersion, WorldID: "world-local-only", Site: "private-site", Clock: 1800000000, BudgetCents: 1000,
		Items: []world.LedgerItemSpec{{ID: "item-local-only", OnHandUnits: 10, UnitCents: 125}}}
	tokens := map[string]string{}
	creds := map[world.LedgerRole]world.LedgerCredential{}
	paths := map[world.LedgerRole]string{}
	write := func(name string, value any) string {
		t.Helper()
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(root, name)
		if err := privatefile.WriteExclusive(path, raw); err != nil {
			t.Fatal(err)
		}
		return path
	}
	for i, role := range []world.LedgerRole{world.LedgerBuyer, world.LedgerFinance, world.LedgerWarehouse, world.LedgerScheduler, world.LedgerAdmin, world.LedgerAuditor} {
		id := "actor-local-" + string(role)
		token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{byte(i + 1)}, 32))
		spec.Actors = append(spec.Actors, world.LedgerActorSpec{ID: id, Role: role})
		tokens[id] = token
		creds[role] = world.LedgerCredential{Actor: id, Token: token}
		paths[role] = write(string(role)+".json", creds[role])
	}
	ledger, err := world.CreateLedger(ctx, dir, spec, tokens)
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	invoke := func(args ...string) []byte {
		t.Helper()
		var out, diag bytes.Buffer
		if err := Run(ctx, append([]string{"world", "ledger"}, args...), &out, &diag); err != nil {
			t.Fatalf("world ledger %s: %v %s", args[0], err, diag.String())
		}
		for _, token := range tokens {
			if bytes.Contains(out.Bytes(), []byte(token)) || bytes.Contains(diag.Bytes(), []byte(token)) {
				t.Fatal("credential leaked in local output")
			}
		}
		return out.Bytes()
	}
	goal := "Draft three units of the available item in this synthetic world."
	propose := func(role world.LedgerRole, response string, duringCall func()) llm.LedgerAdvice {
		t.Helper()
		provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			data, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
			}
			if r.Header.Get("Authorization") != "" || strings.Contains(string(data), "-local-") || strings.Contains(string(data), "private-site") {
				t.Error("local identifier leaked to model")
			}
			for _, token := range tokens {
				if bytes.Contains(data, []byte(token)) {
					t.Error("credential leaked to model")
				}
			}
			var request struct {
				Model     string                           `json:"model"`
				MaxTokens int                              `json:"max_completion_tokens"`
				Messages  []struct{ Role, Content string } `json:"messages"`
			}
			if err := json.Unmarshal(data, &request); err != nil || request.Model != "fixture-model" || request.MaxTokens != 256 || len(request.Messages) != 2 {
				t.Error("invalid structured model contract", err)
			} else {
				var facts struct {
					Goal  string           `json:"goal"`
					Role  world.LedgerRole `json:"role"`
					Items []map[string]any `json:"items"`
				}
				if err := json.Unmarshal([]byte(request.Messages[1].Content), &facts); err != nil || facts.Goal != goal || facts.Role != role || len(facts.Items) != 1 || facts.Items[0]["unit_cents"] != float64(125) {
					t.Error("proposal did not use real authorized ledger facts", err)
				}
			}
			if duringCall != nil {
				duringCall()
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
				"finish_reason": "stop", "message": map[string]any{"content": response},
			}}, "usage": map[string]int{"completion_tokens": 14}})
		}))
		defer provider.Close()
		var result llm.LedgerAdvice
		if err := json.Unmarshal(invoke("advise", "--state-dir", dir, "--credential", paths[role], "--goal", goal, "--endpoint", provider.URL+"/propose", "--model", "fixture-model"), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	counts := func(revision int64) world.LedgerState {
		t.Helper()
		state, err := ledger.Snapshot(ctx, creds[world.LedgerAuditor])
		if err != nil || state.Revision != revision {
			t.Fatalf("actual world revision: %+v %v", state, err)
		}
		verification, err := ledger.Verify(ctx, creds[world.LedgerAuditor])
		if err != nil || verification.Events != revision {
			t.Fatalf("actual history length: %+v %v", verification, err)
		}
		return state
	}
	const makeDraft = `{"action":"draft","item_index":0,"units":3,"due_in_seconds":900}`
	result := propose(world.LedgerBuyer, makeDraft, nil)
	if result.Source != "model" || result.Reason != "ready_for_review" || result.Proposal == nil || result.Preview == nil ||
		result.InputSHA256 == "" || result.OutputSHA256 == "" || result.UsageState != "partial" ||
		result.Usage == nil || result.Usage.PromptTokens != nil || result.Usage.CompletionTokens == nil || *result.Usage.CompletionTokens != 14 ||
		result.Preview.NextState.Revision != 1 || len(result.Preview.NextState.Orders) != 1 || result.Preview.NextState.Orders[0].PriceCents != 375 {
		t.Fatalf("invalid verified proposal: %+v", result)
	}
	if state := counts(0); len(state.Orders) != 0 {
		t.Fatal("AI advice created an order without operator execution")
	}
	var receipt world.LedgerEvent
	if err := json.Unmarshal(invoke("apply", "--state-dir", dir, "--credential", paths[world.LedgerBuyer], "--command", write("approved.json", result.Proposal)), &receipt); err != nil ||
		receipt.AfterSHA256 != result.Preview.AfterSHA256 {
		t.Fatalf("explicit application did not match verified proposal: %+v %v", receipt, err)
	}
	if state := counts(1); len(state.Orders) != 1 || state.Orders[0].Status != world.OrderDraft {
		t.Fatalf("unexpected state after explicit application: %+v", state)
	}
	for _, tc := range []struct {
		role             world.LedgerRole
		response, reason string
	}{
		{world.LedgerBuyer, `{"action":"approve","order_index":0}`, "action_not_permitted"},
		{world.LedgerFinance, `{"action":"approve","order_index":0}`, "domain_rule_rejected"},
		{world.LedgerBuyer, `{"action":"draft","item_index":0,"units":1,"due_in_seconds":900,"target_actor":"actor-local-administrator"}`, "invalid_response"},
	} {
		got := propose(tc.role, tc.response, nil)
		if got.Reason != tc.reason || got.Proposal != nil || got.Preview != nil || got.Source != "none" {
			t.Fatalf("unsafe or invalid proposal admitted: %+v", got)
		}
		counts(1)
	}
	stale := propose(world.LedgerBuyer, makeDraft, func() {
		_, err := ledger.Apply(ctx, creds[world.LedgerBuyer], world.LedgerCommand{ID: "cmd-concurrent", Action: world.LedgerDraft,
			ExpectedWorldRevision: 1, OrderID: "order-concurrent", ItemID: spec.Items[0].ID, Units: 1, Deadline: spec.Clock + 900})
		if err != nil {
			t.Error("normal concurrent command", err)
		}
	})
	if stale.Reason != "stale_state" || stale.Proposal != nil || stale.Preview != nil || len(counts(2).Orders) != 2 {
		t.Fatalf("stale model output admitted: %+v", stale)
	}
	provider := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("a local identifier or credential in the goal reached the provider")
	}))
	defer provider.Close()
	for _, forbidden := range []string{creds[world.LedgerBuyer].Token, creds[world.LedgerAuditor].Token, creds[world.LedgerBuyer].Actor, spec.WorldID, spec.Site, spec.Items[0].ID, "order-concurrent", "actor-hidden"} {
		var out, diag bytes.Buffer
		err := Run(ctx, []string{"world", "ledger", "advise", "--state-dir", dir, "--credential", paths[world.LedgerBuyer],
			"--goal", "Review " + forbidden, "--endpoint", provider.URL + "/propose", "--model", "fixture-model"}, &out, &diag)
		if err == nil || out.Len() != 0 || strings.Contains(err.Error(), forbidden) {
			t.Fatal("local reference in goal was not safely rejected")
		}
	}
	for _, configuration := range []struct{ endpoint, model, credential string }{
		{provider.URL + "/propose", creds[world.LedgerAuditor].Token, paths[world.LedgerBuyer]},
		{provider.URL + "/actor-hidden", "fixture-model", paths[world.LedgerBuyer]},
		{provider.URL + "/propose", "actor-hidden", paths[world.LedgerBuyer]},
		{provider.URL + "/propose", "fixture-model", write("case-credential.json", map[string]string{"Actor": creds[world.LedgerBuyer].Actor, "token": creds[world.LedgerBuyer].Token})},
	} {
		var out, diag bytes.Buffer
		err := Run(ctx, []string{"world", "ledger", "advise", "--state-dir", dir, "--credential", configuration.credential,
			"--goal", goal, "--endpoint", configuration.endpoint, "--model", configuration.model}, &out, &diag)
		if err == nil || out.Len() != 0 || strings.Contains(err.Error(), creds[world.LedgerAuditor].Token) {
			t.Fatal("private reference in provider configuration or ambiguous credential was not safely rejected")
		}
	}
	counts(2)
}
