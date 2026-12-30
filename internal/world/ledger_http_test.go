package world

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

type ledgerHTTPResult struct {
	status int
	body   []byte
	err    error
}

func TestLedgerHTTPRealClientsAndBoundary(t *testing.T) {
	ledger, _, tokens := createLedgerFixture(t)
	for _, invalid := range []string{"0.0.0.0:0", "localhost:0", "127.0.0.2:0", "[::]:0", "192.0.2.1:0", "127.0.0.1"} {
		if server, err := ListenLedgerHTTP(ledger, invalid); err == nil {
			server.Close()
			t.Fatalf("nonliteral local listener accepted: %q", invalid)
		}
	}
	server, err := ListenLedgerHTTP(ledger, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(3 * time.Second):
			t.Error("HTTP service did not shut down after context cancellation")
		}
	})
	clients := []*http.Client{
		{Transport: &http.Transport{}, Timeout: 3 * time.Second},
		{Transport: &http.Transport{}, Timeout: 3 * time.Second},
	}
	for _, client := range clients {
		t.Cleanup(client.CloseIdleConnections)
	}
	call := func(client *http.Client, method, path string, cred LedgerCredential, body []byte, mutate func(*http.Request)) ledgerHTTPResult {
		r, err := http.NewRequestWithContext(ctx, method, "http://"+server.Address()+path, bytes.NewReader(body))
		if err != nil {
			return ledgerHTTPResult{err: err}
		}
		if cred.Actor != "" {
			r.Header.Set("X-World-Actor", cred.Actor)
			r.Header.Set("Authorization", "Bearer "+cred.Token)
		}
		if method == http.MethodPost {
			r.Header.Set("Content-Type", "application/json")
		}
		if mutate != nil {
			mutate(r)
		}
		response, err := client.Do(r)
		if err != nil {
			return ledgerHTTPResult{err: err}
		}
		defer response.Body.Close()
		data, err := io.ReadAll(response.Body)
		if response.Header.Get("Access-Control-Allow-Origin") != "" || response.Header.Get("Cache-Control") != "no-store" {
			t.Error("unexpected cross-origin or cache header")
		}
		for _, token := range tokens {
			if bytes.Contains(data, []byte(token)) {
				t.Error("HTTP response leaked an actor token")
			}
		}
		return ledgerHTTPResult{status: response.StatusCode, body: data, err: err}
	}
	check := func(result ledgerHTTPResult, want int, payload any) {
		t.Helper()
		if result.err != nil || result.status != want {
			t.Fatalf("expected HTTP %d: status=%d err=%v body=%s", want, result.status, result.err, result.body)
		}
		if payload != nil && json.Unmarshal(result.body, payload) != nil {
			t.Fatalf("bad JSON: %s", result.body)
		}
	}
	buyer, finance, warehouse, auditor := credential(tokens, "buyer"), credential(tokens, "finance"), credential(tokens, "warehouse"), credential(tokens, "auditor")
	get := func(client *http.Client, path string, actor LedgerCredential) ledgerHTTPResult {
		return call(client, http.MethodGet, path, actor, nil, nil)
	}
	state := func() (state LedgerState) {
		t.Helper()
		check(get(clients[0], "/v1/snapshot", auditor), http.StatusOK, &state)
		return state
	}
	check(get(clients[0], "/v1/snapshot", LedgerCredential{}), http.StatusUnauthorized, nil)
	check(get(clients[0], "/v1/snapshot", LedgerCredential{Actor: buyer.Actor, Token: finance.Token}), http.StatusForbidden, nil)
	check(call(clients[0], http.MethodGet, "/v1/snapshot", auditor, nil, func(r *http.Request) { r.Host = "other.invalid" }), http.StatusForbidden, nil)
	check(call(clients[0], http.MethodGet, "/v1/snapshot", auditor, nil, func(r *http.Request) { r.Header.Set("Origin", "null") }), http.StatusForbidden, nil)
	check(call(clients[0], http.MethodGet, "/v1/snapshot", auditor, nil, func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }), http.StatusForbidden, nil)
	check(call(clients[0], http.MethodGet, "/v1/snapshot", auditor, nil, func(r *http.Request) { r.Header.Add("Authorization", "Bearer "+auditor.Token) }), http.StatusUnauthorized, nil)
	check(get(clients[0], "/v1/other", auditor), http.StatusNotFound, nil)
	check(call(clients[0], http.MethodPost, "/v1/snapshot", auditor, nil, nil), http.StatusMethodNotAllowed, nil)
	check(get(clients[0], "/v1/history?limit=%ZZ", auditor), http.StatusBadRequest, nil)
	check(get(clients[0], "/v1/history?limit=9999999", auditor), http.StatusBadRequest, nil)
	check(get(clients[0], "/v1/history?limit=1&limit=2", auditor), http.StatusBadRequest, nil)
	for _, malformed := range []string{
		`{"id":"cmd-one","action":"draft","order_id":"order-a","item_id":"item-paper","units":4,"deadline_unix_seconds":1800003600}`,
		`{"id":"cmd-one","action":"draft","expected_world_revision":null,"order_id":"order-a","item_id":"item-paper","units":4,"deadline_unix_seconds":1800003600}`,
		`{"id":"cmd-one","action":"draft","Expected_World_Revision":0,"order_id":"order-a","item_id":"item-paper","units":4,"deadline_unix_seconds":1800003600}`,
		`{"id":"cmd-one","id":"cmd-two","action":"draft","expected_world_revision":0,"order_id":"order-a","item_id":"item-paper","units":4,"deadline_unix_seconds":1800003600}`,
		`{"id":"cmd-one","action":"draft","expected_world_revision":0,"order_id":"order-a","item_id":"item-paper","units":4,"deadline_unix_seconds":1800003600,"extra":1}`,
	} {
		check(call(clients[0], http.MethodPost, "/v1/apply", buyer, []byte(malformed), nil), http.StatusBadRequest, nil)
	}
	check(call(clients[0], http.MethodPost, "/v1/preview", buyer, []byte(strings.Repeat("x", MaxLedgerCommandBytes+1)), nil), http.StatusRequestEntityTooLarge, nil)
	check(call(clients[0], http.MethodPost, "/v1/preview", buyer, []byte("{}"), func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }), http.StatusUnsupportedMediaType, nil)
	if got := state(); got.Revision != 0 {
		t.Fatal("invalid HTTP input mutated world")
	}
	commands := []LedgerCommand{
		{ID: "cmd-first", Action: LedgerDraft, OrderID: "order-first", ItemID: "item-paper", Units: 3, Deadline: 1800003600},
		{ID: "cmd-second", Action: LedgerDraft, OrderID: "order-second", ItemID: "item-paper", Units: 3, Deadline: 1800003600},
	}
	results := make(chan ledgerHTTPResult, 2)
	var wg sync.WaitGroup
	for i := range commands {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results <- call(clients[i], http.MethodPost, "/v1/apply", buyer, ledgerJSON(commands[i]), nil)
		}(i)
	}
	wg.Wait()
	first, second := <-results, <-results
	if first.status == http.StatusConflict {
		first, second = second, first
	}
	var draft LedgerEvent
	check(first, http.StatusOK, &draft)
	check(second, http.StatusConflict, nil)
	if got := state(); got.Revision != 1 || len(got.Orders) != 1 {
		t.Fatal("concurrent clients created an inconsistent state", got)
	}
	// Two independent clients repeat one identical command; both must see
	// the first committed event instead of adding a second state transition.
	command := LedgerCommand{ID: "cmd-submit", Action: LedgerSubmit, OrderID: draft.Command.OrderID, ExpectedWorldRevision: 1, ExpectedOrderRevision: 1}
	for _, client := range clients {
		wg.Add(1)
		go func(c *http.Client) {
			defer wg.Done()
			results <- call(c, http.MethodPost, "/v1/apply", buyer, ledgerJSON(command), nil)
		}(client)
	}
	wg.Wait()
	var a, b LedgerEvent
	check(<-results, http.StatusOK, &a)
	check(<-results, http.StatusOK, &b)
	if a.SHA256 != b.SHA256 || state().Revision != 2 {
		t.Fatal("concurrent HTTP retry did not return one receipt", a, b)
	}
	for i, step := range []struct {
		actor  LedgerCredential
		action LedgerAction
	}{
		{finance, LedgerApprove}, {warehouse, LedgerAllocate}, {warehouse, LedgerReceive},
	} {
		command := LedgerCommand{ID: "cmd-" + string(step.action), Action: step.action, OrderID: draft.Command.OrderID, ExpectedWorldRevision: int64(i + 2), ExpectedOrderRevision: int64(i + 2)}
		check(call(clients[0], http.MethodPost, "/v1/preview", buyer, ledgerJSON(command), nil), http.StatusForbidden, nil)
		var preview LedgerPreview
		check(call(clients[0], http.MethodPost, "/v1/preview", step.actor, ledgerJSON(command), nil), http.StatusOK, &preview)
		if state().Revision != int64(i+2) {
			t.Fatal("HTTP preview wrote business state")
		}
		var receipt LedgerEvent
		check(call(clients[1], http.MethodPost, "/v1/apply", step.actor, ledgerJSON(command), nil), http.StatusOK, &receipt)
		if receipt.AfterSHA256 != preview.AfterSHA256 {
			t.Fatal("HTTP preview and apply differ")
		}
	}
	for _, client := range clients {
		client.CloseIdleConnections()
	}
	reconnected := &http.Client{Transport: &http.Transport{}, Timeout: 3 * time.Second}
	defer reconnected.CloseIdleConnections()
	var final LedgerState
	check(get(reconnected, "/v1/snapshot", auditor), http.StatusOK, &final)
	if final.Revision != 5 || final.Orders[0].Status != OrderReceived || final.Items[0].OnHandUnits != 7 || final.Budget.SpentCents != 300 {
		t.Fatal("reconnected client saw inconsistent committed state", final)
	}
	var events []LedgerEvent
	check(get(reconnected, "/v1/history?after=2&limit=3", auditor), http.StatusOK, &events)
	if len(events) != 3 || events[0].Sequence != 3 || events[2].Sequence != 5 {
		t.Fatal("history across reconnect is inconsistent", events)
	}
	check(get(reconnected, "/v1/history", buyer), http.StatusForbidden, nil)
	check(get(reconnected, "/v1/replay?revision=1", buyer), http.StatusForbidden, nil)
	check(get(reconnected, "/v1/replay?revision=1&revision=2", auditor), http.StatusBadRequest, nil)
	check(get(reconnected, "/v1/replay?revision=6", auditor), http.StatusUnprocessableEntity, nil)
	var replay LedgerReplay[LedgerState]
	check(get(reconnected, "/v1/replay?revision=3", auditor), http.StatusOK, &replay)
	if replay.State.Revision != 3 || replay.Verification.StateSHA256 != events[0].AfterSHA256 ||
		replay.Verification.HeadSHA256 != events[0].SHA256 || replay.ObservedAt == nil || replay.ObservedAt.UnixNano() != events[0].ObservedAt || state().Revision != 5 {
		t.Fatal("replayed snapshot diverged from history or changed current state")
	}
	var verified LedgerVerification
	check(get(reconnected, "/v1/verify", auditor), http.StatusOK, &verified)
	if verified.Events != 5 || verified.StateSHA256 != ledgerDigest(final) || verified.HeadSHA256 != events[2].SHA256 {
		t.Fatal("HTTP independent verification differs from business state", verified)
	}
}
