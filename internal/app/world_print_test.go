package app

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/world"
)

func TestWorldPrintCLI(t *testing.T) {
	root, err := privatefile.MkdirTemp(t.TempDir(), "printing-cli-")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "state")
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
	spec := world.PrintSpec{Version: world.PrintVersion, WorldID: "world-cli-print", Site: "synthetic-printing", Clock: 1800000000,
		Materials: []world.PrintMaterialSpec{{ID: "material-test", Sheets: 100}}, Products: []world.PrintProductSpec{{ID: "product-test", MaterialID: "material-test", LineClass: "format-a", SheetsPerUnit: 2, MinutesPerUnit: 2}}, Lines: []world.PrintLineSpec{{ID: "line-test", Class: "format-a", OperatorID: "actor-operator"}}}
	tokens, credentials := map[string]string{}, map[world.LedgerRole]string{}
	for i, role := range []world.LedgerRole{world.PrintCustomer, world.PrintPlanner, world.PrintOperator, world.PrintQuality, world.PrintDispatch, world.LedgerScheduler, world.LedgerAdmin, world.LedgerAuditor} {
		id := "actor-" + string(role)
		spec.Actors = append(spec.Actors, world.LedgerActorSpec{ID: id, Role: role})
		token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{byte(i + 1)}, 32))
		tokens[id] = token
		credentials[role] = write(id+".json", world.LedgerCredential{Actor: id, Token: token})
	}
	invoke := func(want error, args ...string) []byte {
		t.Helper()
		var out, diag bytes.Buffer
		err := Run(t.Context(), append([]string{"world", "print"}, args...), &out, &diag)
		if !errors.Is(err, want) {
			t.Fatalf("%v: %v %s", args, err, diag.String())
		}
		if want != nil && out.Len() != 0 {
			t.Fatal("denied print command returned output")
		}
		for _, token := range tokens {
			if bytes.Contains(out.Bytes(), []byte(token)) || bytes.Contains(diag.Bytes(), []byte(token)) {
				t.Fatal("credential leaked")
			}
		}
		return out.Bytes()
	}
	var verification world.LedgerVerification
	if err := json.Unmarshal(invoke(nil, "init", "--state-dir", dir, "--spec", write("spec.json", spec), "--tokens", write("tokens.json", tokens)), &verification); err != nil || verification.Events != 0 {
		t.Fatal("invalid printing genesis")
	}
	request := write("request.json", world.PrintCommand{ID: "cmd-request", Action: world.PrintRequest, OrderID: "order-test", ProductID: "product-test", Units: 2, Deadline: spec.Clock + 3600})
	invoke(world.ErrLedgerPermission, "apply", "--state-dir", dir, "--credential", credentials[world.PrintPlanner], "--command", request)
	var preview world.PrintPreview
	if err := json.Unmarshal(invoke(nil, "preview", "--state-dir", dir, "--credential", credentials[world.PrintCustomer], "--command", request), &preview); err != nil || preview.NextState.Revision != 1 || len(preview.NextState.Actors) != 1 || len(preview.NextState.Orders) != 1 || len(preview.NextState.Materials) != 0 {
		t.Fatal("incorrect customer preview")
	}
	var snapshot world.PrintState
	if err := json.Unmarshal(invoke(nil, "snapshot", "--state-dir", dir, "--credential", credentials[world.LedgerAuditor]), &snapshot); err != nil || snapshot.Revision != 0 || len(snapshot.Orders) != 0 {
		t.Fatal("preview or denied command wrote print state")
	}
	var event world.PrintEvent
	first := invoke(nil, "apply", "--state-dir", dir, "--credential", credentials[world.PrintCustomer], "--command", request)
	if err := json.Unmarshal(first, &event); err != nil || event.AfterSHA256 != preview.AfterSHA256 {
		t.Fatal("request differs from preview")
	}
	if retry := invoke(nil, "apply", "--state-dir", dir, "--credential", credentials[world.PrintCustomer], "--command", request); !bytes.Equal(first, retry) {
		t.Fatal("exact request retry changed receipt")
	}
	approve := write("approve.json", world.PrintCommand{ID: "cmd-approve", Action: world.PrintApprove, ExpectedWorldRevision: 1, OrderID: "order-test", ExpectedOrderRevision: 1})
	invoke(nil, "apply", "--state-dir", dir, "--credential", credentials[world.PrintPlanner], "--command", approve)
	schedule := write("schedule.json", world.PrintCommand{ID: "cmd-schedule", Action: world.PrintScheduleBatch, ExpectedWorldRevision: 2, OrderID: "order-test", ExpectedOrderRevision: 2, BatchID: "batch-test", LineID: "line-test", Units: 2, Start: spec.Clock})
	invoke(nil, "apply", "--state-dir", dir, "--credential", credentials[world.PrintPlanner], "--command", schedule)
	if err := json.Unmarshal(invoke(nil, "verify", "--state-dir", dir, "--credential", credentials[world.LedgerAuditor]), &verification); err != nil || verification.Events != 3 {
		t.Fatal("printing history could not be reconstructed")
	}
}
