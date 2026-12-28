package app

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/defensereview"
	"github.com/Coff0xc/sahara/internal/operator"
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
