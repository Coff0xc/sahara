package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
)

func TestLocalRankerLoopback(t *testing.T) {
	ctx := t.Context()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, err := io.ReadAll(r.Body)
		if err != nil || r.URL.Path != "/v1/chat/completions" || r.Method != http.MethodPost {
			t.Error("wrong protocol")
		}
		for _, forbidden := range []string{"private-marker", "2088-05-05", "59837", "purchasing", "purchase-review", "rebuild_index", "retry_sync", "api_key"} {
			if bytes.Contains(body, []byte(forbidden)) {
				t.Error("leaked private data")
			}
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"[1,0]"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()
	g := enterprise.DraftModel{Name: "synthetic-selector", Port: server.Listener.Addr().(*net.TCPAddr).Port, Enabled: true, Revision: strings.Repeat("b", 64)}
	p := &enterprise.DraftPrompt{Template: "purchase-review", Language: "zh-CN", Industry: "software", Reference: 59837, Amount: 59837, Date: "2088-05-05", Department: "purchasing"}
	if x, err := rankLocal(ctx, g, time.Second, p, []string{"summary", "cross_check"}); err != nil || x != "cross_check" {
		t.Fatal(x, err)
	}
	if x, err := rankLocal(ctx, g, time.Second, nil, []string{"retry_sync", "rebuild_index"}); err != nil || x != "rebuild_index" {
		t.Fatal(x, err)
	}
	g.Enabled = false
	if _, err := rankLocal(ctx, g, time.Second, p, []string{"summary", "cross_check"}); err == nil || calls.Load() != 2 {
		t.Fatal("disabled contact")
	}
}

func TestLocalRankerRejectsProviderCommandsAndRedirects(t *testing.T) {
	var follow atomic.Int32
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { follow.Add(1) }))
	defer destination.Close()
	for _, body := range []string{
		"redirect",
		`{"choices":[{"message":{"content":"[0,0]"},"finish_reason":"stop"}]}`,
		`{"choices":[{"message":{"content":"[1,0]","tool_calls":[{}]},"finish_reason":"stop"}]}`,
		`{"choices":[{"message":{"content":"invented_action"},"finish_reason":"stop"}]}`,
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if body == "redirect" {
				http.Redirect(w, r, destination.URL, http.StatusFound)
				return
			}
			_, _ = io.WriteString(w, body)
		}))
		g := enterprise.DraftModel{Name: "synthetic-selector", Port: server.Listener.Addr().(*net.TCPAddr).Port, Enabled: true, Revision: strings.Repeat("b", 64)}
		_, err := rankLocal(t.Context(), g, time.Second, nil, []string{"retry_sync", "rebuild_index"})
		server.Close()
		if err == nil || follow.Load() != 0 {
			t.Fatal("untrusted reply or redirect accepted")
		}
	}
}

func TestLocalDraftCLIModelAndBudget(t *testing.T)       { runLocalCLI(t, false) }
func TestLocalRemediationCLIModelAndBudget(t *testing.T) { runLocalCLI(t, true) }
func runLocalCLI(t *testing.T, limited bool) {
	var count atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"[1,0]"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()
	now := time.Unix(1800000000, 0).UTC()
	dir := filepath.Join(t.TempDir(), "local-drafts")
	if err := privatefile.Mkdir(dir); err != nil {
		t.Fatal(err)
	}
	binding, _ := enterprise.ParseBinding("synthetic/asia/site-a/local")
	spec := enterprise.SyntheticCalendar(binding)
	p, err := enterprise.CompileCalendar(binding, spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = enterprise.PublishCalendar(dir, binding, spec, p.SHA256); err != nil {
		t.Fatal(err)
	}
	put := func(n string, v any) {
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if err = privatefile.WriteExclusive(filepath.Join(dir, n), data); err != nil {
			t.Fatal(err)
		}
	}
	operatorAccount := operator.Account{ID: "synthetic-publisher", Revision: 1, Role: operator.Publisher, Status: "active", Issued: now.Unix(), Expires: now.Unix() + 1200}
	grant := enterprise.DraftAuthority{Format: "sahara-ai-lab-v1", Binding: binding, Calendar: p.SHA256, Template: enterprise.DraftTemplate,
		Publisher: operatorAccount, Reviewer: "synthetic-reviewer", MaxCalls: 100, UnitMicros: 3, MaxMicros: 300, TimeoutMS: 2000,
		Automatic: true, Allowed: []string{"retry_sync", "rebuild_index"}, Operations: 1,
		Local: &enterprise.DraftModel{Name: "synthetic-selector", Port: server.Listener.Addr().(*net.TCPAddr).Port, Enabled: true, Revision: strings.Repeat("b", 64)}}
	put("sahara-ai-authority.json", grant)
	put("sahara-ai-policy.json", enterprise.SitePolicy{Format: enterprise.PolicyFormat, Binding: binding, Revision: 1, From: now, Until: now.Add(time.Hour),
		Grants: []enterprise.SiteGrant{{Operator: operatorAccount.ID, Revision: 1, Role: operator.Publisher, Level: "site", Permissions: []enterprise.Permission{{Action: "publish", Class: "scenario"}}}}})
	run := func(args ...string) enterprise.DraftEntry {
		var out bytes.Buffer
		var reply struct {
			Result     enterprise.DraftEntry
			Authorized bool `json:"field_authorized"`
		}
		if code := runDraft(append([]string{args[0], binding.Key(), dir}, args[1:]...), strings.NewReader(""), &out, now); code != 0 || json.Unmarshal(out.Bytes(), &reply) != nil || reply.Authorized {
			t.Fatal("local CLI", code)
		}
		return reply.Result
	}
	if limited {
		for _, bad := range []string{"0", "1.0", "+1", "01", "101", "-1", ""} {
			if runDraft([]string{"model", binding.Key(), dir, bad}, strings.NewReader(""), io.Discard, now) != 2 || count.Load() != 0 {
				t.Fatal("invalid limit")
			}
		}
		draft := run("model", "2")
		if draft.Batch.Calls != 2 || draft.Batch.Accepted != 2 || draft.Batch.Documents[2].Source != "budget" || count.Load() != 2 {
			t.Fatal("shared quota")
		}
		seal := func(action, key string) {
			put("sahara-ai-review.json", enterprise.DraftReview{Format: "sahara-ai-review-v1", Binding: binding, Reviewer: grant.Reviewer, Reference: "synthetic-" + action,
				Action: action, SHA: key, Policy: draft.Batch.Policy, From: now.Unix(), Until: now.Unix() + 600})
		}
		seal("approve", draft.SHA)
		if run("approve", draft.SHA).State != "approved" {
			t.Fatal("approval")
		}
		if err := os.Remove(filepath.Join(dir, "sahara-ai-review.json")); err != nil {
			t.Fatal(err)
		}
		request := func(action, key string, code int, result any) {
			var out bytes.Buffer
			got := runRemediation([]string{action, binding.Key(), dir, key}, strings.NewReader(""), &out, now)
			if got != code || json.Unmarshal(out.Bytes(), result) != nil {
				t.Fatal(action, got)
			}
		}
		var response struct{ Result enterprise.RemediationPreview }
		request("preview-model", draft.SHA, 0, &response)
		v := response.Result
		if v.Plan.ManualOnly || v.Plan.Action != "rebuild_index" || v.Plan.Source != "local-ranking-v1" || v.Plan.ModelRevision != grant.Local.Revision || count.Load() != 3 {
			t.Fatalf("wrong ranking source=%q manual=%v action=%q calls=%d", v.Plan.Source, v.Plan.ManualOnly, v.Plan.Action, count.Load())
		}
		var applied struct{ Result enterprise.RemediationReceipt }
		request("apply", v.Operation, 1, &applied)
		if applied.Result.Result != "approval_required" {
			t.Fatal("approval was not required")
		}
		seal("apply", v.Operation)
		for _, state := range []string{"applied", "duplicate"} {
			request("apply", v.Operation, 0, &applied)
			if applied.Result.Result != state || applied.Result.Reference != "synthetic-apply" || count.Load() != 3 {
				t.Fatal("side effect", applied.Result.Result)
			}
		}
		if next := run("model"); next.Batch.Calls != 97 || count.Load() != 100 {
			t.Fatal("shared budget reset")
		}
		t.Log("rank calls=2+1+97 approved operation applied=1 duplicate=1 unauthorized=0")
		return
	}
	first := time.Now()
	result := run("model")
	elapsed := time.Since(first)
	if result.State != "pending" || result.Batch.Accepted != 100 || result.Batch.Estimated != 300 || result.Batch.Measured != nil ||
		result.Batch.ModelRevision != grant.Local.Revision || len(result.Batch.Documents) != 100 || count.Load() != 100 {
		t.Fatal("model accounting", count.Load(), result.Batch.Accepted)
	}
	var lines = map[string]int{}
	for _, d := range result.Batch.Documents {
		if d.Choice.Purpose != "cross_check" || !slices.Contains([]string{"zh-CN", "en"}, d.Choice.Language) {
			t.Fatal("wrong model choice")
		}
		lines[d.Choice.Template+"/"+d.Choice.Language]++
	}
	if len(lines) != 4 {
		t.Fatal(lines)
	}
	for _, v := range lines {
		if v != 25 {
			t.Fatal(lines)
		}
	}
	if repeat := run("model"); repeat.Batch.Calls != 0 || count.Load() != 100 {
		t.Fatal("quota reset")
	}
	put("sahara-ai-review.json", enterprise.DraftReview{Format: "sahara-ai-review-v1", Binding: binding, Reviewer: grant.Reviewer, Reference: "synthetic-review",
		Action: "approve", SHA: result.SHA, Policy: result.Batch.Policy, From: now.Unix(), Until: now.Unix() + 600})
	if run("approve", result.SHA).State != "approved" || run("replay", result.SHA).SHA != result.SHA || count.Load() != 100 {
		t.Fatal("replay touched provider")
	}
	t.Logf("loopback_fixture rows=100 groups=4 accepted=100 elapsed=%s additional_calls_after_restart=0", elapsed)
}
