package app

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/defensereview"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/pkg/trialprotocol"
	"github.com/google/uuid"
)

func TestDefenseRegressionVerifyCLI(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	snap := casework.Snapshot{Case: casework.Case{ID: uuid.NewString(), Anchor: uuid.NewString(), Created: 1, Revision: 1}}
	snap.Gaps = []casework.Gap{{Code: "anchor_missing", Event: snap.Case.Anchor}}
	snap.Findings = casework.Evaluate(nil, nil, snap.Gaps)
	b, err := casework.Sign(snap, key)
	if err != nil {
		t.Fatal(err)
	}
	r, err := defensereview.NewRegression(b, "", "access-control", uuid.NewString(), defensereview.Decision{
		Actor: "operator:creator", Role: operator.Analyst, Action: "create", At: 1}, key)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	save := func(name string, raw []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	report, _ := json.Marshal(r)
	bundle, _ := json.Marshal(b)
	args := []string{"verify-regression", "--case", save("case.json", bundle), "--case-public", save("key", []byte(hex.EncodeToString(pub))), "--report", save("report.json", report)}
	var output bytes.Buffer
	if err = runDefenseReview(t.Context(), args, &output, io.Discard); err != nil || !bytes.Contains(output.Bytes(), []byte(`"verdict":"unknown"`)) {
		t.Fatal(err, output.String())
	}
	r.Verdict = "pass"
	raw, _ := json.Marshal(r)
	save("report.json", raw)
	if runDefenseReview(t.Context(), args, io.Discard, io.Discard) == nil {
		t.Fatal("accepted altered report")
	}
}

func TestDefenseFrozenBuildGate(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	c := casework.Case{ID: uuid.NewString(), Anchor: uuid.NewString(), Created: 1, Revision: 1}
	first := casework.BusinessProof{Site: "northwind", Asset: "asset-index", Generation: 1, Revision: 1, State: "approved",
		InventorySHA256: strings.Repeat("a", 64), SourceEvent: strings.Repeat("b", 64), EffectiveMS: 1000, SnapshotMS: 1000, ReplyStatus: 200}
	second := first
	second.SourceEvent, second.PreviousRevision, second.Revision = strings.Repeat("c", 64), first.SourceEvent, 2
	second.EffectiveMS, second.SnapshotMS, second.ReplyStatus = 2000, 2000, 403
	session := uuid.NewString()
	snap := casework.Snapshot{Case: c, Facts: []casework.Fact{
		{ID: c.Anchor, Session: session, Protocol: "http", Sequence: 1, Received: 1000, Action: job.Open, ScenarioVersion: "artifact-search@1", Business: &first},
		{ID: uuid.NewString(), Session: session, Protocol: "http", Sequence: 2, Received: 2000, Action: job.Submit, ScenarioVersion: "artifact-search@1", Business: &second, Decision: "validated_write_denied"},
	}}
	snap.Findings = casework.Evaluate(snap.Facts, nil, nil)
	b, err := casework.Sign(snap, key)
	if err != nil {
		t.Fatal(err)
	}
	author := defensereview.Decision{Action: "create", Actor: "operator:creator", Role: operator.Analyst, At: 1}
	r, err := defensereview.NewRegression(b, snap.Facts[1].ID, "access-control", uuid.NewString(), author, key)
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"approve", "run", "verify", "signoff"} {
		d := defensereview.Decision{Actor: "operator:reviewer", Role: operator.Approver, At: 2, Action: action}
		if action == "run" {
			d.Actor, d.Role = author.Actor, author.Role
		}
		r, err = r.Advance(t.Context(), b, d, key)
		if err != nil {
			t.Fatal(action, err)
		}
	}
	dir := t.TempDir()
	save := func(name string, v any) string {
		t.Helper()
		raw, e := json.Marshal(v)
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(filepath.Join(dir, name), raw, 0600); e != nil {
			t.Fatal(e)
		}
		return trialprotocol.HashHex(raw)
	}
	keyPath := filepath.Join(dir, "key")
	if err = os.WriteFile(keyPath, []byte(hex.EncodeToString(pub)), 0600); err != nil {
		t.Fatal(err)
	}
	p := defensereview.BuildPlan{Entries: []defensereview.BuildEntry{{ID: r.ID, Input: r.InputSHA, Expected: r.Details[0].SHA}}}
	check := func(want string) {
		t.Helper()
		args := []string{"defense-review", "check", "--case-public", keyPath, "--manifest", filepath.Join(dir, "plan.json"), "--manifest-sha256", save("plan.json", p)}
		var out bytes.Buffer
		err := Run(t.Context(), args, &out, io.Discard)
		var response struct {
			Pass  bool
			Items []defensereview.BuildCheck
		}
		if json.Unmarshal(out.Bytes(), &response) != nil || len(response.Items) != 1 || response.Items[0].Status != want || response.Pass != (want == "unchanged") || (err == nil) != response.Pass {
			t.Fatalf("%s: %v %s", want, err, out.String())
		}
		if want == "unchanged" {
			p.MaxChanged = 1
			save("plan.json", p)
			if Run(t.Context(), args, io.Discard, io.Discard) == nil {
				t.Fatal("changed threshold accepted")
			}
		}
	}
	save("sahara-regression-"+r.ID+".json", r)
	check("missing")
	save("sahara-case-"+r.ID+".json", b)
	check("unchanged")
	p.Entries[0].Expected = strings.Repeat("e", 64)
	check("outdated")
	r.Status = "released"
	save("sahara-regression-"+r.ID+".json", r)
	check("invalid")
}
