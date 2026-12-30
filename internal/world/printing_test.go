package world

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

func printFixture(t *testing.T) (*PrintLedger, PrintSpec, string, map[string]string) {
	t.Helper()
	spec := PrintSpec{Version: PrintVersion, WorldID: "world-print", Site: "synthetic-printing", Clock: 1800000000,
		Materials: []PrintMaterialSpec{{ID: "material-paper", Sheets: 100}, {ID: "material-limited", Sheets: 6}},
		Products:  []PrintProductSpec{{ID: "product-sheet", MaterialID: "material-paper", LineClass: "format-a", SheetsPerUnit: 2, MinutesPerUnit: 2}, {ID: "product-card", MaterialID: "material-limited", LineClass: "format-b", SheetsPerUnit: 3, MinutesPerUnit: 1}},
		Lines:     []PrintLineSpec{{ID: "line-a", Class: "format-a", OperatorID: "actor-operator"}, {ID: "line-b", Class: "format-a", OperatorID: "actor-operator"}, {ID: "line-c", Class: "format-b", OperatorID: "actor-operator-other"}}}
	tokens := map[string]string{}
	for i, role := range printRoles() {
		id := "actor-" + string(role)
		spec.Actors = append(spec.Actors, LedgerActorSpec{ID: id, Role: role})
		tokens[id] = base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{byte(i + 1)}, 32))
	}
	for i, entry := range []struct {
		id   string
		role LedgerRole
	}{{"customer-other", PrintCustomer}, {"operator-other", PrintOperator}} {
		id := "actor-" + entry.id
		spec.Actors = append(spec.Actors, LedgerActorSpec{ID: id, Role: entry.role})
		tokens[id] = base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{byte(i + 30)}, 32))
	}
	dir, err := privatefile.MkdirTemp(t.TempDir(), "printing-")
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := CreatePrint(t.Context(), dir, spec, tokens)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ledger.Close() })
	return ledger, spec, dir, tokens
}

func TestPrintingMaterialQualityRerunDeliveryAndAbort(t *testing.T) {
	ledger, spec, dir, tokens := printFixture(t)
	ctx := t.Context()
	auditor := credential(tokens, "auditor")
	snapshot := func() PrintState {
		t.Helper()
		s, err := ledger.Snapshot(ctx, auditor)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	issue := func(role string, cmd PrintCommand, want error) PrintEvent {
		t.Helper()
		before := snapshot()
		cmd.ExpectedWorldRevision = before.Revision
		if i, found := before.orderIndex(cmd.OrderID); found {
			cmd.ExpectedOrderRevision = before.Orders[i].Revision
		}
		if i, found := before.batchIndex(cmd.BatchID); found {
			cmd.ExpectedBatchRevision = before.Batches[i].Revision
		}
		event, err := ledger.Apply(ctx, credential(tokens, role), cmd)
		if !errors.Is(err, want) {
			t.Fatalf("%s: got %v want %v", cmd.ID, err, want)
		}
		after := snapshot()
		if want != nil {
			if !reflect.DeepEqual(after, before) {
				t.Fatal("denied production command changed authority")
			}
		} else if event.Sequence != before.Revision+1 || event.BeforeSHA256 != ledgerDigest(before) || event.AfterSHA256 != ledgerDigest(after) {
			t.Fatal("print receipt does not bind actual state")
		}
		return event
	}
	request := func(customer, id, product string, units, deadline int64) PrintEvent {
		return issue(customer, PrintCommand{ID: "cmd-request-" + id, Action: PrintRequest, OrderID: "order-" + id, ProductID: product, Units: units, Deadline: deadline}, nil)
	}
	orderStep := func(role, id, order string, action PrintAction, want error) {
		issue(role, PrintCommand{ID: "cmd-" + id, Action: action, OrderID: "order-" + order}, want)
	}
	batchStep := func(role, id, batch string, action PrintAction, want error) {
		issue(role, PrintCommand{ID: "cmd-" + id, Action: action, BatchID: "batch-" + batch}, want)
	}
	schedule := func(id, order, line string, units, start int64, want error) {
		issue("planner", PrintCommand{ID: "cmd-schedule-" + id, Action: PrintScheduleBatch, OrderID: "order-" + order, BatchID: "batch-" + id, LineID: line, Units: units, Start: start}, want)
	}
	advance := func(id string, clock int64) {
		issue("scheduler", PrintCommand{ID: "cmd-" + id, Action: PrintAdvance, AdvanceTo: clock}, nil)
	}
	inspect := func(id, batch string, accepted int64) PrintEvent {
		return issue("quality", PrintCommand{ID: "cmd-" + id, Action: PrintInspect, BatchID: "batch-" + batch, AcceptedUnits: accepted}, nil)
	}
	order := func(id string) PrintOrder {
		s := snapshot()
		i, found := s.orderIndex("order-" + id)
		if !found {
			t.Fatal("missing print order")
		}
		return s.Orders[i]
	}
	batch := func(id string) PrintBatch {
		s := snapshot()
		i, found := s.batchIndex("batch-" + id)
		if !found {
			t.Fatal("missing print batch")
		}
		return s.Batches[i]
	}
	material := func(id string) PrintMaterial { s := snapshot(); return s.Materials[s.materialIndex(id)] }
	now := spec.Clock
	deadline := now + 7200
	firstStart := now + 60
	firstEnd := firstStart + 720
	sideEnd := firstEnd + 480
	rerunEnd := sideEnd + 720
	first := request("customer", "main", "product-sheet", 10, deadline)
	orderStep("customer", "wrong-approve", "main", PrintApprove, ErrLedgerPermission)
	orderStep("planner", "approve-main", "main", PrintApprove, nil)
	schedule("first", "main", "line-a", 6, firstStart, nil)
	if m := material("material-paper"); m.ReservedSheets != 12 || m.OnHandSheets != 100 || m.ConsumedSheets != 0 {
		t.Fatal("schedule consumed or overreserved physical-unit records")
	}
	schedule("excess", "main", "line-b", 5, firstEnd, ErrLedgerRule)
	request("customer-other", "side", "product-sheet", 4, deadline)
	orderStep("planner", "approve-side", "side", PrintApprove, nil)
	schedule("overlapping", "side", "line-b", 4, firstStart, ErrLedgerConflict)
	schedule("side", "side", "line-b", 4, firstEnd, nil)
	advance("first-start", firstStart)
	batchStep("operator-other", "wrong-operator", "first", PrintStartBatch, ErrLedgerPermission)
	batchStep("operator", "start-first", "first", PrintStartBatch, nil)
	if m := material("material-paper"); m.ReservedSheets != 8 || m.ConsumedSheets != 12 || m.OnHandSheets != 88 {
		t.Fatal("actual start did not consume exact paper quantity")
	}
	batchStep("operator", "early-finish", "first", PrintFinishBatch, ErrLedgerRule)
	orderStep("planner", "cancel-running", "main", PrintCancelOrder, ErrLedgerRule)
	advance("first-end", firstEnd)
	batchStep("operator", "cannot-run-two-lines", "side", PrintStartBatch, ErrLedgerConflict)
	batchStep("operator", "finish-first", "first", PrintFinishBatch, nil)
	batchStep("operator", "start-side", "side", PrintStartBatch, nil)
	issue("operator", PrintCommand{ID: "cmd-self-inspect", Action: PrintInspect, BatchID: "batch-first", AcceptedUnits: 6}, ErrLedgerPermission)
	inspect("quality-first", "first", 4)
	if b := batch("first"); b.AcceptedUnits != 4 || b.RejectedUnits != 2 || b.Status != PrintBatchInspected || order("main").AcceptedUnits != 4 || material("material-paper").WasteSheets != 4 {
		t.Fatal("partial quality output and waste did not affect order/material")
	}
	orderStep("dispatch", "deliver-insufficient", "main", PrintDeliver, ErrLedgerRule)
	schedule("rerun", "main", "line-a", 6, sideEnd, nil)
	advance("side-end", sideEnd)
	batchStep("operator", "finish-side", "side", PrintFinishBatch, nil)
	zero := inspect("quality-zero", "side", 0)
	raw := ledgerJSON(zero.Command)
	if !bytes.Contains(raw, []byte(`"accepted_units":0`)) {
		t.Fatal("zero accepted units missing on wire")
	}
	if cmd, err := DecodePrintCommand(raw); err != nil || cmd != zero.Command {
		t.Fatal("zero output wire roundtrip", err)
	}
	if b := batch("side"); b.RejectedUnits != 4 || b.AcceptedUnits != 0 || material("material-paper").WasteSheets != 12 {
		t.Fatal("all-defective batch treated as useful output")
	}
	batchStep("operator", "start-rerun", "rerun", PrintStartBatch, nil)
	advance("rerun-end", rerunEnd)
	batchStep("operator", "finish-rerun", "rerun", PrintFinishBatch, nil)
	inspect("quality-rerun", "rerun", 6)
	if got := order("main"); got.Status != PrintOrderReady || got.AcceptedUnits != 10 || got.DeliveredUnits != 0 {
		t.Fatal("rerun did not complete required quality output")
	}
	orderStep("dispatch", "deliver-main", "main", PrintDeliver, nil)
	if got := order("main"); got.Status != PrintOrderDelivered || got.DeliveredUnits != 10 {
		t.Fatal("authorized delivery missing")
	}
	orderStep("planner", "cancel-side", "side", PrintCancelOrder, nil)
	if m := material("material-paper"); m.OnHandSheets != 68 || m.ReservedSheets != 0 || m.ConsumedSheets != 32 || m.WasteSheets != 12 {
		t.Fatalf("material does not reconcile after reruns: %+v", m)
	}
	// A customer may withdraw a request but cannot manipulate approved work.
	request("customer-other", "withdraw", "product-sheet", 2, deadline)
	orderStep("customer", "foreign-withdraw", "withdraw", PrintCancelOrder, ErrLedgerPermission)
	orderStep("customer-other", "own-withdraw", "withdraw", PrintCancelOrder, nil)
	request("customer", "limited", "product-card", 3, deadline)
	orderStep("planner", "approve-limited", "limited", PrintApprove, nil)
	schedule("no-paper", "limited", "line-c", 3, rerunEnd, ErrLedgerRule)
	schedule("limited", "limited", "line-c", 2, rerunEnd, nil)
	batchStep("planner", "cancel-limited-batch", "limited", PrintCancelBatch, nil)
	if m := material("material-limited"); m.OnHandSheets != 6 || m.ReservedSheets != 0 || m.ConsumedSheets != 0 {
		t.Fatal("cancelled booking failed to release limited paper")
	}
	orderStep("planner", "cancel-limited-order", "limited", PrintCancelOrder, nil)
	// A missed future booking releases exact paper; overrunning a running
	// batch is terminal discarded input and still leaves demand unfilled.
	request("customer", "expiry", "product-sheet", 3, deadline)
	orderStep("planner", "approve-expiry", "expiry", PrintApprove, nil)
	schedule("missed", "expiry", "line-a", 3, rerunEnd+60, nil)
	advance("missed-start", rerunEnd+61)
	if b := batch("missed"); b.Status != PrintBatchExpired || b.DiscardedUnits != 0 || material("material-paper").ReservedSheets != 0 {
		t.Fatal("missed scheduled batch consumed actual material")
	}
	schedule("interrupted", "expiry", "line-a", 3, rerunEnd+61, nil)
	batchStep("operator", "start-interrupted", "interrupted", PrintStartBatch, nil)
	advance("overrun", rerunEnd+61+360+1)
	if b := batch("interrupted"); b.Status != PrintBatchInterrupted || b.DiscardedUnits != 3 || b.AcceptedUnits != 0 {
		t.Fatal("overrun fabricated inspected output")
	}
	request("customer", "uninspected", "product-sheet", 2, deadline)
	orderStep("planner", "approve-uninspected", "uninspected", PrintApprove, nil)
	start := snapshot().Clock
	schedule("uninspected", "uninspected", "line-a", 2, start, nil)
	batchStep("operator", "start-uninspected", "uninspected", PrintStartBatch, nil)
	advance("uninspected-finish", start+240)
	batchStep("operator", "finish-uninspected", "uninspected", PrintFinishBatch, nil)
	advance("orders-expired", deadline)
	if got := order("uninspected"); got.Status != PrintOrderExpired || got.AcceptedUnits != 0 || got.DeliveredUnits != 0 {
		t.Fatal("uninspected order became delivered")
	}
	if b := batch("uninspected"); b.Status != PrintBatchExpired || b.DiscardedUnits != 2 || b.InspectorID != "" {
		t.Fatal("expired uninspected material not accounted as discarded")
	}
	if m := material("material-paper"); m.OnHandSheets != 58 || m.ConsumedSheets != 42 || m.WasteSheets != 22 || m.ReservedSheets != 0 {
		t.Fatalf("final material balance mismatch %+v", m)
	}
	if event, err := ledger.Apply(ctx, credential(tokens, "customer"), first.Command); err != nil || !reflect.DeepEqual(event, first) {
		t.Fatal("exact order retry differs", err)
	}
	if event, err := ledger.Apply(ctx, credential(tokens, "quality"), zero.Command); err != nil || !reflect.DeepEqual(event, zero) {
		t.Fatal("exact zero quality retry differs", err)
	}
	final := snapshot()
	verified, err := ledger.Verify(ctx, auditor)
	if err != nil || verified.Events != final.Revision || verified.StateSHA256 != ledgerDigest(final) {
		t.Fatal("production history did not verify", err)
	}
	normal, _, _ := initializePrint(spec)
	wrong := final
	wrong.Materials = append([]PrintMaterial(nil), final.Materials...)
	wrong.Materials[0].WasteSheets++
	if err := validatePrintState(normal, wrong); !errors.Is(err, ErrLedgerIntegrity) {
		t.Fatal("material counter corruption accepted")
	}
	if err := ledger.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenPrint(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if got, err := reopened.Snapshot(ctx, auditor); err != nil || !reflect.DeepEqual(got, final) {
		t.Fatal("reopened production state differs", err)
	}
	if got, err := reopened.Verify(ctx, auditor); err != nil || got != verified {
		t.Fatal("reopened production history differs", err)
	}
	var eventBytes []byte
	if err := reopened.db.QueryRowContext(ctx, "SELECT event FROM ledger_events WHERE seq=2").Scan(&eventBytes); err != nil {
		t.Fatal(err)
	}
	var altered PrintEvent
	if json.Unmarshal(eventBytes, &altered) != nil {
		t.Fatal("read actual old production event")
	}
	altered.ObservedAt++
	altered.SHA256 = altered.digest()
	if _, err := reopened.db.ExecContext(ctx, "UPDATE ledger_events SET event=? WHERE seq=2", ledgerJSON(altered)); err != nil {
		t.Fatal(err)
	}
	if _, err := reopened.Verify(ctx, auditor); !errors.Is(err, ErrLedgerIntegrity) {
		t.Fatal("rehashed production event bypassed independent history", err)
	}
}

func TestPrintingConcurrentSlotsAndIdempotentReservations(t *testing.T) {
	ledger, spec, dir, tokens := printFixture(t)
	ctx := t.Context()
	customer := credential(tokens, "customer")
	planner := credential(tokens, "planner")
	for i, id := range []string{"a", "b"} {
		if _, err := ledger.Apply(ctx, customer, PrintCommand{ID: "cmd-request-" + id, Action: PrintRequest, ExpectedWorldRevision: int64(i * 2), OrderID: "order-" + id, ProductID: "product-sheet", Units: 10, Deadline: spec.Clock + 3600}); err != nil {
			t.Fatal(err)
		}
		if _, err := ledger.Apply(ctx, planner, PrintCommand{ID: "cmd-approve-" + id, Action: PrintApprove, ExpectedWorldRevision: int64(i*2 + 1), OrderID: "order-" + id, ExpectedOrderRevision: 1}); err != nil {
			t.Fatal(err)
		}
	}
	other, err := OpenPrint(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	var wg sync.WaitGroup
	type result struct {
		cmd   PrintCommand
		event PrintEvent
		err   error
	}
	results := make(chan result, 2)
	for i, client := range []*PrintLedger{ledger, other} {
		wg.Add(1)
		go func(i int, client *PrintLedger) {
			defer wg.Done()
			id := []string{"a", "b"}[i]
			cmd := PrintCommand{ID: "cmd-schedule-" + id, Action: PrintScheduleBatch, ExpectedWorldRevision: 4, OrderID: "order-" + id, ExpectedOrderRevision: 2, BatchID: "batch-" + id, LineID: "line-" + id, Units: 10, Start: spec.Clock}
			event, err := client.Apply(ctx, planner, cmd)
			results <- result{cmd, event, err}
		}(i, client)
	}
	wg.Wait()
	close(results)
	var win, lose result
	for got := range results {
		if got.err == nil {
			win = got
		} else if errors.Is(got.err, ErrLedgerConflict) {
			lose = got
		} else {
			t.Fatal(got.err)
		}
	}
	if win.event.Sequence != 5 || lose.cmd.ID == "" {
		t.Fatal("expected one slot reservation winner")
	}
	lose.cmd.ExpectedWorldRevision = 5
	if _, err := other.Apply(ctx, planner, lose.cmd); !errors.Is(err, ErrLedgerConflict) {
		t.Fatal("competing overlapping operator slot was accepted", err)
	}
	if event, err := ledger.Apply(ctx, planner, win.cmd); err != nil || !reflect.DeepEqual(event, win.event) {
		t.Fatal("slot retry changed receipt", err)
	}
	lose.cmd.Start = spec.Clock + 1200
	if _, err := other.Apply(ctx, planner, lose.cmd); err != nil {
		t.Fatal("adjacent legal reservation refused", err)
	}
	state, err := ledger.Snapshot(ctx, credential(tokens, "auditor"))
	if err != nil || state.Revision != 6 || state.Materials[state.materialIndex("material-paper")].ReservedSheets != 40 {
		t.Fatal("concurrent reservation paper mismatch")
	}
	if got, err := other.Verify(ctx, credential(tokens, "auditor")); err != nil || got.Events != 6 {
		t.Fatal("concurrent history failed", err)
	}
}

func TestPrintingActualHTTPPrivateCustomerViewAndWire(t *testing.T) {
	ledger, spec, _, tokens := printFixture(t)
	ctx := t.Context()
	apply := func(role string, cmd PrintCommand) {
		t.Helper()
		s, err := ledger.Snapshot(ctx, credential(tokens, "auditor"))
		if err != nil {
			t.Fatal(err)
		}
		cmd.ExpectedWorldRevision = s.Revision
		if i, ok := s.orderIndex(cmd.OrderID); ok {
			cmd.ExpectedOrderRevision = s.Orders[i].Revision
		}
		if i, ok := s.batchIndex(cmd.BatchID); ok {
			cmd.ExpectedBatchRevision = s.Batches[i].Revision
		}
		if _, err := ledger.Apply(ctx, credential(tokens, role), cmd); err != nil {
			t.Fatal(err)
		}
	}
	apply("customer", PrintCommand{ID: "cmd-private-order", Action: PrintRequest, OrderID: "order-private", ProductID: "product-sheet", Units: 1, Deadline: spec.Clock + 3600})
	apply("planner", PrintCommand{ID: "cmd-private-approve", Action: PrintApprove, OrderID: "order-private"})
	apply("planner", PrintCommand{ID: "cmd-private-batch", Action: PrintScheduleBatch, OrderID: "order-private", BatchID: "batch-private", LineID: "line-a", Units: 1, Start: spec.Clock})
	apply("operator", PrintCommand{ID: "cmd-private-start", Action: PrintStartBatch, BatchID: "batch-private"})
	apply("scheduler", PrintCommand{ID: "cmd-private-end", Action: PrintAdvance, AdvanceTo: spec.Clock + 120})
	apply("operator", PrintCommand{ID: "cmd-private-finish", Action: PrintFinishBatch, BatchID: "batch-private"})
	server, err := ListenPrintHTTP(ledger, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	serviceCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- server.Serve(serviceCtx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	clients := []*http.Client{{Transport: &http.Transport{}, Timeout: 3 * time.Second}, {Transport: &http.Transport{}, Timeout: 3 * time.Second}}
	for _, client := range clients {
		t.Cleanup(client.CloseIdleConnections)
	}
	call := func(client *http.Client, role, path string, body []byte, want int, out any) {
		t.Helper()
		method := http.MethodGet
		if body != nil {
			method = http.MethodPost
		}
		r, err := http.NewRequestWithContext(serviceCtx, method, "http://"+server.Address()+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if role != "" {
			r.Header.Set("X-World-Actor", "actor-"+role)
			r.Header.Set("Authorization", "Bearer "+tokens["actor-"+role])
		}
		if body != nil {
			r.Header.Set("Content-Type", "application/json")
		}
		resp, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != want {
			t.Fatalf("%s expected %d got %d %s", path, want, resp.StatusCode, raw)
		}
		for _, token := range tokens {
			if bytes.Contains(raw, []byte(token)) {
				t.Fatal("credential leaked")
			}
		}
		if out != nil && json.Unmarshal(raw, out) != nil {
			t.Fatal("invalid JSON response")
		}
	}
	var full, owner, other PrintState
	call(clients[0], "auditor", "/v1/snapshot", nil, http.StatusOK, &full)
	call(clients[0], "customer", "/v1/snapshot", nil, http.StatusOK, &owner)
	call(clients[1], "customer-other", "/v1/snapshot", nil, http.StatusOK, &other)
	if len(owner.Orders) != 1 || len(owner.Batches) != 0 || len(owner.Materials) != 0 || len(owner.Lines) != 0 || len(owner.Actors) != 1 || len(other.Orders) != 0 || len(other.Actors) != 1 || len(full.Batches) != 1 || len(other.Products) != len(full.Products) {
		t.Fatal("customer projection leaked production records or hid public catalog")
	}
	customerCommand := PrintCommand{ID: "cmd-own-preview", Action: PrintRequest, ExpectedWorldRevision: full.Revision, OrderID: "order-other", ProductID: "product-sheet", Units: 1, Deadline: spec.Clock + 3600}
	var customerPreview PrintPreview
	call(clients[1], "customer-other", "/v1/preview", ledgerJSON(customerCommand), http.StatusOK, &customerPreview)
	authoritative, err := ledger.preview(ctx, credential(tokens, "customer-other"), customerCommand)
	if err != nil || len(customerPreview.NextState.Orders) != 1 || customerPreview.NextState.Orders[0].ID != "order-other" || len(customerPreview.NextState.Batches) != 0 || len(customerPreview.NextState.Materials) != 0 || customerPreview.BeforeSHA256 != ledgerDigest(full) || customerPreview.AfterSHA256 != authoritative.AfterSHA256 {
		t.Fatal("customer preview exposed private batches or lost authoritative digest", err)
	}
	cmd := PrintCommand{ID: "cmd-zero-inspect", Action: PrintInspect, ExpectedWorldRevision: full.Revision, BatchID: "batch-private", ExpectedBatchRevision: 3, AcceptedUnits: 0}
	raw := ledgerJSON(cmd)
	for _, bad := range [][]byte{bytes.Replace(raw, []byte(`,"accepted_units":0`), nil, 1), bytes.Replace(raw, []byte(`"accepted_units":0`), []byte(`"accepted_units":null`), 1), append(bytes.Clone(raw[:len(raw)-1]), []byte(`,"units":0}`)...)} {
		call(clients[0], "quality", "/v1/apply", bad, http.StatusBadRequest, nil)
	}
	call(clients[0], "operator", "/v1/apply", raw, http.StatusForbidden, nil)
	var preview PrintPreview
	call(clients[0], "quality", "/v1/preview", raw, http.StatusOK, &preview)
	if preview.NextState.Batches[0].RejectedUnits != 1 {
		t.Fatal("zero quality preview did not account rejected unit")
	}
	var before PrintState
	call(clients[1], "auditor", "/v1/snapshot", nil, http.StatusOK, &before)
	if !reflect.DeepEqual(full, before) {
		t.Fatal("preview or denial wrote authority")
	}
	var event, retry PrintEvent
	call(clients[0], "quality", "/v1/apply", raw, http.StatusOK, &event)
	call(clients[1], "quality", "/v1/apply", raw, http.StatusOK, &retry)
	if event.AfterSHA256 != preview.AfterSHA256 || !reflect.DeepEqual(event, retry) {
		t.Fatal("zero output HTTP receipt differs")
	}
	for i, id := range []string{"order-private", "order-nonexistent"} {
		foreign := PrintCommand{ID: []string{"cmd-foreign-cancel", "cmd-missing-cancel"}[i], Action: PrintCancelOrder, ExpectedWorldRevision: event.Sequence, OrderID: id, ExpectedOrderRevision: 1}
		call(clients[1], "customer-other", "/v1/apply", ledgerJSON(foreign), http.StatusForbidden, nil)
	}
	call(clients[1], "customer-other", "/v1/history", nil, http.StatusForbidden, nil)
	var verified LedgerVerification
	call(clients[1], "auditor", "/v1/verify", nil, http.StatusOK, &verified)
	if verified.StateSHA256 != event.AfterSHA256 || verified.Events != event.Sequence {
		t.Fatal("customer projection affected actual quality history")
	}
}

func TestPrintingOperatorRevocationReleasesAndDiscardsActualInput(t *testing.T) {
	ledger, spec, _, tokens := printFixture(t)
	ctx := t.Context()
	auditor := credential(tokens, "auditor")
	issue := func(role string, cmd PrintCommand, want error) {
		t.Helper()
		before, err := ledger.Snapshot(ctx, auditor)
		if err != nil {
			t.Fatal(err)
		}
		cmd.ExpectedWorldRevision = before.Revision
		if i, found := before.orderIndex(cmd.OrderID); found {
			cmd.ExpectedOrderRevision = before.Orders[i].Revision
		}
		if i, found := before.batchIndex(cmd.BatchID); found {
			cmd.ExpectedBatchRevision = before.Batches[i].Revision
		}
		_, err = ledger.Apply(ctx, credential(tokens, role), cmd)
		if !errors.Is(err, want) {
			t.Fatalf("%s got %v want %v", cmd.ID, err, want)
		}
		if want != nil {
			after, err := ledger.Snapshot(ctx, auditor)
			if err != nil || !reflect.DeepEqual(before, after) {
				t.Fatal("denied work changed authority")
			}
		}
	}
	issue("customer", PrintCommand{ID: "cmd-order", Action: PrintRequest, OrderID: "order-revoke", ProductID: "product-sheet", Units: 4, Deadline: spec.Clock + 3600}, nil)
	issue("planner", PrintCommand{ID: "cmd-approve", Action: PrintApprove, OrderID: "order-revoke"}, nil)
	issue("planner", PrintCommand{ID: "cmd-running-plan", Action: PrintScheduleBatch, OrderID: "order-revoke", BatchID: "batch-running", LineID: "line-a", Units: 2, Start: spec.Clock}, nil)
	issue("planner", PrintCommand{ID: "cmd-future-plan", Action: PrintScheduleBatch, OrderID: "order-revoke", BatchID: "batch-future", LineID: "line-b", Units: 2, Start: spec.Clock + 240}, nil)
	issue("operator", PrintCommand{ID: "cmd-running-start", Action: PrintStartBatch, BatchID: "batch-running"}, nil)
	issue("administrator", PrintCommand{ID: "cmd-revoke-operator", Action: PrintRevoke, TargetActor: "actor-operator"}, nil)
	s, err := ledger.Snapshot(ctx, auditor)
	if err != nil {
		t.Fatal(err)
	}
	material := s.Materials[s.materialIndex("material-paper")]
	if material.OnHandSheets != 96 || material.ReservedSheets != 0 || material.ConsumedSheets != 4 || material.WasteSheets != 4 || s.Batches[0].Status != PrintBatchCancelled || s.Batches[0].DiscardedUnits != 0 || s.Batches[1].Status != PrintBatchInterrupted || s.Batches[1].DiscardedUnits != 2 || s.Lines[0].BookedBatches != 0 || s.Lines[0].ActiveBatchID != "" || s.Lines[1].BookedBatches != 0 {
		t.Fatal("operator revocation failed to release scheduled input and discard only actual consumed input")
	}
	if _, err := ledger.Snapshot(ctx, credential(tokens, "operator")); !errors.Is(err, ErrLedgerPermission) {
		t.Fatal("revoked operator still has read authority")
	}
	issue("planner", PrintCommand{ID: "cmd-inactive-line", Action: PrintScheduleBatch, OrderID: "order-revoke", BatchID: "batch-inactive", LineID: "line-a", Units: 2, Start: spec.Clock}, ErrLedgerRule)
	issue("planner", PrintCommand{ID: "cmd-cancel-order", Action: PrintCancelOrder, OrderID: "order-revoke"}, nil)
	if got, err := ledger.Verify(ctx, auditor); err != nil || got.Events != 7 {
		t.Fatalf("revocation replay mismatch %+v %v", got, err)
	}
}
