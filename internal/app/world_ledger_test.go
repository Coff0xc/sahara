package app

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/world"
)

func TestWorldLedgerCLI(t *testing.T) {
	ctx := t.Context()
	root, err := privatefile.MkdirTemp(t.TempDir(), "world-cli-")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "state")
	spec := world.LedgerSpec{Version: world.LedgerVersion, WorldID: "world-paperco", Site: "paperco", Clock: 1800000000, BudgetCents: 1000,
		Items: []world.LedgerItemSpec{{ID: "item-notebook", OnHandUnits: 10, UnitCents: 125}}}
	tokens := map[string]string{}
	credentials := map[world.LedgerRole]string{}
	write := func(name string, value any) string {
		t.Helper()
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(root, name)
		if err := privatefile.WriteExclusive(path, data); err != nil {
			t.Fatal(err)
		}
		return path
	}
	for i, role := range []world.LedgerRole{world.LedgerBuyer, world.LedgerFinance, world.LedgerWarehouse, world.LedgerScheduler, world.LedgerAdmin, world.LedgerAuditor} {
		id := "actor-" + string(role)
		token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{byte(i + 1)}, 32))
		spec.Actors = append(spec.Actors, world.LedgerActorSpec{ID: id, Role: role})
		tokens[id] = token
		credentials[role] = write(id+".json", world.LedgerCredential{Actor: id, Token: token})
	}
	invoke := func(want error, args ...string) []byte {
		t.Helper()
		var out, diag bytes.Buffer
		commands := append([]string{"world", "ledger"}, args...)
		err := Run(ctx, commands, &out, &diag)
		if !errors.Is(err, want) {
			t.Fatalf("%v: %v %s", args, err, diag.String())
		}
		if want != nil && out.Len() != 0 {
			t.Fatal("rejected command returned output")
		}
		for _, token := range tokens {
			if bytes.Contains(out.Bytes(), []byte(token)) || bytes.Contains(diag.Bytes(), []byte(token)) {
				t.Fatal("credential leaked in CLI output")
			}
		}
		return out.Bytes()
	}
	initial := invoke(nil, "init", "--state-dir", dir, "--spec", write("spec.json", spec), "--tokens", write("tokens.json", tokens))
	var verification world.LedgerVerification
	if err := json.Unmarshal(initial, &verification); err != nil || verification.Events != 0 || verification.WorldID != spec.WorldID || verification.StateSHA256 == "" {
		t.Fatalf("invalid initialization result: %+v %v", verification, err)
	}
	initialState := func(role world.LedgerRole) world.LedgerState {
		t.Helper()
		var state world.LedgerState
		out := invoke(nil, "snapshot", "--state-dir", dir, "--credential", credentials[role])
		if err := json.Unmarshal(out, &state); err != nil {
			t.Fatal(err)
		}
		return state
	}
	commandFiles := []string{}
	commands := []struct {
		role world.LedgerRole
		cmd  world.LedgerCommand
	}{
		{world.LedgerBuyer, world.LedgerCommand{ID: "cmd-create", Action: world.LedgerDraft, ExpectedWorldRevision: 0, OrderID: "order-pencil", ItemID: "item-notebook", Units: 3, Deadline: spec.Clock + 900}},
		{world.LedgerBuyer, world.LedgerCommand{ID: "cmd-submit", Action: world.LedgerSubmit, ExpectedWorldRevision: 1, OrderID: "order-pencil", ExpectedOrderRevision: 1}},
		{world.LedgerFinance, world.LedgerCommand{ID: "cmd-approve", Action: world.LedgerApprove, ExpectedWorldRevision: 2, OrderID: "order-pencil", ExpectedOrderRevision: 2}},
		{world.LedgerWarehouse, world.LedgerCommand{ID: "cmd-allocate", Action: world.LedgerAllocate, ExpectedWorldRevision: 3, OrderID: "order-pencil", ExpectedOrderRevision: 3}},
		{world.LedgerWarehouse, world.LedgerCommand{ID: "cmd-receive", Action: world.LedgerReceive, ExpectedWorldRevision: 4, OrderID: "order-pencil", ExpectedOrderRevision: 4}},
	}
	var first []byte
	for i, entry := range commands {
		path := write(entry.cmd.ID+".json", entry.cmd)
		commandFiles = append(commandFiles, path)
		if entry.role == world.LedgerFinance {
			invoke(world.ErrLedgerPermission, "preview", "--state-dir", dir, "--credential", credentials[world.LedgerBuyer], "--command", path)
			invoke(world.ErrLedgerPermission, "apply", "--state-dir", dir, "--credential", credentials[world.LedgerBuyer], "--command", path)
		}
		var preview world.LedgerPreview
		if err := json.Unmarshal(invoke(nil, "preview", "--state-dir", dir, "--credential", credentials[entry.role], "--command", path), &preview); err != nil || preview.NextState.Revision != int64(i+1) || initialState(world.LedgerAuditor).Revision != int64(i) {
			t.Fatalf("invalid CLI candidate preview: %+v %v", preview, err)
		}
		receipt := invoke(nil, "apply", "--state-dir", dir, "--credential", credentials[entry.role], "--command", path)
		var event world.LedgerEvent
		if err := json.Unmarshal(receipt, &event); err != nil || event.Sequence != int64(i+1) || event.Command != entry.cmd || event.AfterSHA256 != preview.AfterSHA256 {
			t.Fatalf("invalid CLI event: %+v %v", event, err)
		}
		if i == 0 {
			first = receipt
		}
	}
	replay := invoke(nil, "apply", "--state-dir", dir, "--credential", credentials[world.LedgerBuyer], "--command", commandFiles[0])
	if !bytes.Equal(replay, first) {
		t.Fatal("CLI replay changed original receipt")
	}
	state := initialState(world.LedgerAuditor)
	if state.Revision != 5 || len(state.Orders) != 1 || state.Orders[0].Status != world.OrderReceived || state.Budget.SpentCents != 375 || state.Items[0].OnHandUnits != 7 || state.Budget.ReservedCents != 0 || state.Items[0].ReservedUnits != 0 {
		t.Fatalf("independent CLI client observed bad state: %+v", state)
	}
	var events []world.LedgerEvent
	if err := json.Unmarshal(invoke(nil, "history", "--state-dir", dir, "--credential", credentials[world.LedgerAuditor], "--after", "3"), &events); err != nil || len(events) != 2 || events[0].Sequence != 4 || events[1].Sequence != 5 {
		t.Fatalf("CLI history: %+v %v", events, err)
	}
	invoke(world.ErrLedgerPermission, "history", "--state-dir", dir, "--credential", credentials[world.LedgerBuyer])
	if err := json.Unmarshal(invoke(nil, "verify", "--state-dir", dir, "--credential", credentials[world.LedgerAdmin]), &verification); err != nil || verification.Events != 5 || verification.HeadSHA256 != events[1].SHA256 {
		t.Fatalf("CLI replay failure: %+v %v", verification, err)
	}
	if _, err := privatefile.StatRegular(filepath.Join(dir, "purchase-ledger.db")); err != nil {
		t.Fatal(err)
	}
	// Strict duplicate-key validation is part of the real command boundary.
	badPath := filepath.Join(root, "duplicate.json")
	if err := os.WriteFile(badPath, []byte(`{"id":"cmd-one","id":"cmd-two"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := Run(ctx, []string{"world", "ledger", "apply", "--state-dir", dir, "--credential", credentials[world.LedgerBuyer], "--command", badPath}, &output, &bytes.Buffer{}); err == nil || output.Len() != 0 {
		t.Fatal("duplicate command accepted")
	}
	if after := initialState(world.LedgerAuditor); after.Revision != state.Revision || after.Budget != state.Budget {
		t.Fatal("malformed CLI request altered state")
	}
}
