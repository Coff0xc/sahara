package sensor

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNormalModelsLoopback(t *testing.T) {
	f := newSensorFixture(t, false, 120)
	server := httptest.NewServer(f.runtime.Handler())
	defer server.Close()
	send := func(method, route string, headers http.Header, want int) (http.Header, string) {
		t.Helper()
		request, err := http.NewRequest(method, server.URL+route, nil)
		if err != nil {
			t.Fatal(err)
		}
		if headers != nil {
			request.Header = headers
		}
		response, err := server.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != want {
			t.Fatalf("%s %s: %d want %d, %v", method, route, response.StatusCode, want, err)
		}
		return response.Header, string(body)
	}
	_, index := send(http.MethodGet, normalModelsPath, nil, 200)
	var catalog struct {
		Version int `json:"version"`
		Models  []struct {
			ID      string `json:"id"`
			Catalog string `json:"catalog"`
		} `json:"models"`
	}
	if err := json.Unmarshal([]byte(index), &catalog); err != nil || catalog.Version != 1 || len(catalog.Models) != 2 {
		t.Fatal("model discovery", err)
	}
	for _, model := range catalog.Models {
		hdr, body := send(http.MethodGet, model.Catalog, nil, 200)
		if !json.Valid([]byte(body)) || !strings.HasPrefix(hdr.Get("Content-Type"), "application/json") || hdr.Get("ETag") == "" {
			t.Fatal("invalid catalog", model.ID)
		}
		if _, body := send(http.MethodGet, model.Catalog, http.Header{"If-None-Match": {hdr.Get("ETag")}}, 304); body != "" {
			t.Fatal("conditional read had body")
		}
	}
	fileRoute := normalModelsPath + "/files/service-guide.txt"
	header, guide := send(http.MethodGet, fileRoute, nil, 200)
	if guide != fileGuide || !strings.HasPrefix(header.Get("Content-Type"), "text/plain") {
		t.Fatal("unexpected file representation")
	}
	head, body := send(http.MethodHead, fileRoute, nil, 200)
	if body != "" || head.Get("ETag") != header.Get("ETag") || head.Get("Content-Length") != header.Get("Content-Length") {
		t.Fatal("HEAD representation mismatch")
	}
	_, part := send(http.MethodGet, fileRoute, http.Header{"Range": {"bytes=0-7"}}, 206)
	if part != fileGuide[:8] {
		t.Fatal("partial read mismatch")
	}
	_, full := send(http.MethodGet, fileRoute, http.Header{"Range": {"bytes=0-1,3-5"}}, 200)
	if full != fileGuide {
		t.Fatal("multi-range should return the bounded full object")
	}
	allow, _ := send(http.MethodPost, fileRoute, nil, 405)
	if allow.Get("Allow") != "GET, HEAD" {
		t.Fatal("operation boundary missing")
	}
	send(http.MethodGet, normalModelsPath+"/missing.json", nil, 404)
	remote := httptest.NewRequest(http.MethodGet, fileRoute, nil)
	remote.RemoteAddr = "192.0.2.5:5000"
	remote.Header.Set("X-Forwarded-For", "127.0.0.1")
	recorder := httptest.NewRecorder()
	f.runtime.Handler().ServeHTTP(recorder, remote)
	if recorder.Code != 404 || strings.Contains(recorder.Body.String(), fileGuide) {
		t.Fatal("non-local request obtained model")
	}
	var events int
	if err := f.database.DB.QueryRow("SELECT COUNT(*) FROM events").Scan(&events); err != nil || events != 0 {
		t.Fatal("local fixture reads must not add visitor observations", events, err)
	}
}
