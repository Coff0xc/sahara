package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDecodeJSONRejectsDuplicateObjectMembers(t *testing.T) {
	request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"action":"read","action":"use"}`))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	var destination struct {
		Action string `json:"action"`
	}
	if DecodeJSON(recorder, request, &destination, MaxAPIBody) {
		t.Fatal("ambiguous JSON request was decoded")
	}
	if recorder.Code != http.StatusUnprocessableEntity || destination.Action != "" {
		t.Fatalf("duplicate-member request produced status %d and value %q", recorder.Code, destination.Action)
	}
}
