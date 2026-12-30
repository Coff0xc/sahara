package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/world"
)

// Exercise the production command dispatcher and actual bound listener with
// an independent HTTP client. The state file is reopened by the CLI after
// server shutdown to establish that HTTP writes use the existing authority.
func TestWorldLedgerServeCLI(t *testing.T) {
	root, err := privatefile.MkdirTemp(t.TempDir(), "world-server-")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "state")
	spec := world.LedgerSpec{Version: world.LedgerVersion, WorldID: "world-stationery", Site: "paperco", Clock: 1800000000, BudgetCents: 1000,
		Items: []world.LedgerItemSpec{{ID: "item-pencil", OnHandUnits: 10, UnitCents: 125}}}
	tokens := map[string]string{}
	for i, role := range []world.LedgerRole{world.LedgerBuyer, world.LedgerFinance, world.LedgerWarehouse, world.LedgerScheduler, world.LedgerAdmin, world.LedgerAuditor} {
		id := "actor-" + string(role)
		spec.Actors = append(spec.Actors, world.LedgerActorSpec{ID: id, Role: role})
		tokens[id] = base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{byte(i + 1)}, 32))
	}
	ledger, err := world.CreateLedger(t.Context(), dir, spec, tokens)
	if err != nil {
		t.Fatal(err)
	}
	if err := ledger.Close(); err != nil {
		t.Fatal(err)
	}
	if err := Run(t.Context(), []string{"world", "ledger", "serve", "--state-dir", dir, "--bind", "0.0.0.0:0"}, io.Discard, io.Discard); err == nil {
		t.Fatal("CLI accepted external bind")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	reader, writer := io.Pipe()
	defer reader.Close()
	done := make(chan error, 1)
	go func() {
		err := Run(ctx, []string{"world", "ledger", "serve", "--state-dir", dir, "--bind", "127.0.0.1:0"}, writer, io.Discard)
		_ = writer.CloseWithError(err)
		done <- err
	}()
	var ready struct{ Address string }
	if err := json.NewDecoder(reader).Decode(&ready); err != nil || ready.Address == "" {
		t.Fatal("server did not announce actual address", err)
	}
	client := &http.Client{Transport: &http.Transport{}, Timeout: 3 * time.Second}
	defer client.CloseIdleConnections()
	command := world.LedgerCommand{ID: "cmd-draft-http", Action: world.LedgerDraft, OrderID: "order-pencil", ItemID: "item-pencil", Units: 2, Deadline: spec.Clock + 900}
	raw, _ := json.Marshal(command)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+ready.Address+"/v1/apply", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+tokens["actor-buyer"])
	req.Header.Set("X-World-Actor", "actor-buyer")
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var receipt world.LedgerEvent
	err = json.NewDecoder(resp.Body).Decode(&receipt)
	_ = resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK || receipt.Sequence != 1 {
		t.Fatalf("HTTP business command: %+v %v", receipt, err)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("world HTTP server did not stop on cancellation")
	}
	file := filepath.Join(root, "auditor.json")
	credential, _ := json.Marshal(world.LedgerCredential{Actor: "actor-auditor", Token: tokens["actor-auditor"]})
	if err := privatefile.WriteExclusive(file, credential); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Run(t.Context(), []string{"world", "ledger", "verify", "--state-dir", dir, "--credential", file}, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	var verified world.LedgerVerification
	if err := json.Unmarshal(out.Bytes(), &verified); err != nil || verified.Events != 1 || verified.HeadSHA256 != receipt.SHA256 || verified.StateSHA256 != receipt.AfterSHA256 {
		t.Fatalf("CLI and HTTP authorities differ after server stop: %+v %v", verified, err)
	}
}
