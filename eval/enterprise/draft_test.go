package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
)

func TestDraftRemediationCLI(t *testing.T) {
	now := time.Unix(1800000000, 0).UTC()
	dir := filepath.Join(t.TempDir(), "materials")
	if err := privatefile.Mkdir(dir); err != nil {
		t.Fatal(err)
	}
	b, _ := enterprise.ParseBinding("synthetic/asia/site-a/local")
	spec := enterprise.SyntheticCalendar(b)
	p, err := enterprise.CompileCalendar(b, spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = enterprise.PublishCalendar(dir, b, spec, p.SHA256); err != nil {
		t.Fatal(err)
	}
	put := func(name string, v any) {
		path := filepath.Join(dir, name)
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if err = privatefile.WriteExclusive(path, raw); err != nil {
			t.Fatal(err)
		}
	}
	args := func(action string) []string { return []string{action, b.Key(), dir} }
	var out bytes.Buffer
	input := strings.NewReader("")
	if runDraft(args("fixture"), input, &out, now) != 1 {
		t.Fatal("missing policy")
	}
	actor := operator.Account{ID: "synthetic-publisher", Revision: 1, Role: operator.Publisher, Status: "active", Issued: now.Unix(), Expires: now.Unix() + 600}
	put("sahara-ai-authority.json", enterprise.DraftAuthority{Format: "sahara-ai-lab-v1", Binding: b, Calendar: p.SHA256,
		Template: enterprise.DraftTemplate, Publisher: actor, Reviewer: "synthetic-reviewer", MaxCalls: 100, UnitMicros: 1,
		MaxMicros: 100, TimeoutMS: 1000, Automatic: true, Allowed: []string{"rebuild_index"}, Operations: 1})
	put("sahara-ai-policy.json", enterprise.SitePolicy{Format: enterprise.PolicyFormat, Binding: b, Revision: 1, From: now, Until: now.Add(time.Hour),
		Grants: []enterprise.SiteGrant{{Operator: actor.ID, Revision: 1, Role: actor.Role, Level: "site", Permissions: []enterprise.Permission{{Action: "publish", Class: "scenario"}}}}})
	out.Reset()
	var draft struct {
		Result enterprise.DraftEntry
		Field  bool `json:"field_authorized"`
		Human  bool `json:"human_acceptance"`
	}
	if runDraft(args("fixture"), input, &out, now) != 0 || json.Unmarshal(out.Bytes(), &draft) != nil || draft.Field || draft.Human || draft.Result.Batch.Accepted != 100 {
		t.Fatal("fixture")
	}
	batch := draft.Result.SHA
	seal := func(action, hash string) {
		put("sahara-ai-review.json", enterprise.DraftReview{Format: "sahara-ai-review-v1", Binding: b, Reviewer: "synthetic-reviewer", Reference: "synthetic-check",
			Policy: draft.Result.Batch.Policy, SHA: hash, Action: action, From: now.Unix(), Until: now.Unix() + 300})
	}
	seal("approve", batch)
	if runDraft(append(args("approve"), batch), input, &out, now) != 0 {
		t.Fatal("approve")
	}
	if err = os.Remove(filepath.Join(dir, "sahara-ai-review.json")); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	var preview struct{ Result enterprise.RemediationPreview }
	if runRemediation(append(args("preview-fixture"), batch), input, &out, now) != 0 || json.Unmarshal(out.Bytes(), &preview) != nil ||
		preview.Result.Plan.Action != "rebuild_index" || preview.Result.Plan.ManualOnly {
		t.Fatal("preview")
	}
	op := preview.Result.Operation
	if runRemediation(append(args("apply"), op), input, &out, now) != 1 {
		t.Fatal("no approval")
	}
	seal("apply", op)
	for _, expected := range []string{"applied", "duplicate"} {
		out.Reset()
		var r struct{ Result enterprise.RemediationReceipt }
		if runRemediation(append(args("apply"), op), input, &out, now) != 0 || json.Unmarshal(out.Bytes(), &r) != nil || r.Result.Result != expected {
			t.Fatal("apply", expected)
		}
	}
	if runDraft(append(args("replay"), batch), input, &out, now) != 0 || runRemediation(append(args("delete"), op), input, &out, now) != 2 {
		t.Fatal("replay or forbidden operation")
	}
}
