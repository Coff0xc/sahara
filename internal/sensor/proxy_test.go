package sensor

import (
	"net/http"
	"testing"

	"github.com/Coff0xc/sahara/internal/api"
)

func TestTrustedProxySeparatesSensorSourceBudgets(t *testing.T) {
	fixture := newSensorFixture(t, false, 1)
	runtime := fixture.runtime
	proxies, err := api.ParseTrustedProxies("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	runtime.trustedProxies = proxies
	send := func(source string) int {
		return performRequest(runtime, http.MethodGet, "/", nil, "127.0.0.1:1000",
			map[string]string{"X-Forwarded-For": source}).Code
	}
	if first, repeated, separate := send("198.51.100.1"), send("198.51.100.1"), send("198.51.100.2"); first != 200 || repeated != 429 || separate != 200 {
		t.Fatalf("per-source budgets: %d, %d, %d", first, repeated, separate)
	}
	var count int
	if err := fixture.database.DB.QueryRow("SELECT COUNT(DISTINCT peer_ref) FROM sessions").Scan(&count); err != nil || count != 2 {
		t.Fatal("proxied sources were not attributed separately")
	}
	health := performRequest(runtime, http.MethodGet, "/_sensor/healthz", nil, "127.0.0.1:1000",
		map[string]string{"X-Forwarded-For": "127.0.0.1"})
	if health.Code != http.StatusNotFound {
		t.Fatal("forwarded address reached directly local health")
	}
}

func TestTrustedProxyPreservesMCPSourceBinding(t *testing.T) {
	fixture := newSensorFixture(t, true, 120)
	runtime := fixture.runtime
	proxies, err := api.ParseTrustedProxies("127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	runtime.trustedProxies = proxies
	headers := map[string]string{"Accept": mcpAccept, "Content-Type": "application/json", "X-Forwarded-For": "198.51.100.1"}
	initialize := []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"fixture","version":"1"}}}`)
	w := performRequest(runtime, http.MethodPost, "/mcp", initialize, "127.0.0.1:1000", headers)
	session := w.Header().Get("Mcp-Session-Id")
	if w.Code != http.StatusOK || session == "" {
		t.Fatal("initialization failed")
	}
	headers["Mcp-Session-Id"] = session
	headers["Mcp-Protocol-Version"] = "2025-11-25"
	notification := []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	w = performRequest(runtime, http.MethodPost, "/mcp", notification, "127.0.0.1:1000", headers)
	if w.Code != http.StatusAccepted {
		t.Fatal("same source could not continue its session")
	}
	headers["X-Forwarded-For"] = "198.51.100.2"
	w = performRequest(runtime, http.MethodPost, "/mcp", notification, "127.0.0.1:1000", headers)
	if w.Code != http.StatusNotFound {
		t.Fatal("different source was not isolated")
	}
}
