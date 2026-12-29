package control

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/privacy"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

func TestCorrelationBindingMismatchIsVisibleWithoutRejectingHistory(t *testing.T) {
	f := newControlFixture(t)
	for _, item := range []struct {
		id, scheme string
		current    bool
	}{
		{"cred-current", model.KeySchemeDerived, true},
		{"cred-other", model.KeySchemeDerived, false},
		{"cred-fallback", model.KeySchemeFallback, false},
	} {
		key := privacy.CredentialRef(f.server.Registry.SharedCorrelationKey(), item.id)
		if !item.current {
			key = strings.Repeat("a", 32)
		}
		obs := model.Observation{
			EventID: uuid.New(), SensorID: "edge-01-http",
			SessionKey: privacy.Digest("fixture", item.id, 64), PeerRef: strings.Repeat("b", 24),
			Transport: "http", Target: "login", Method: "POST", Signals: []model.Signal{},
			CredentialID: item.id, PlacementID: "place-test", CorrelationKey: key, KeyScheme: item.scheme,
		}
		for range 2 {
			if w := f.request(t, http.MethodPost, "/internal/v1/interact", f.node, obs); w.Code != http.StatusOK {
				t.Fatalf("correlation observation rejected: %d", w.Code)
			}
		}
		w := f.request(t, http.MethodGet, "/api/v1/events/"+obs.EventID.String()+"/chain", f.admin, nil)
		var chain store.CredentialChain
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &chain) != nil {
			t.Fatalf("correlation chain missing: %d", w.Code)
		}
		if chain.Complete != item.current || slices.Contains(chain.Gaps, "correlation_key_not_current") != (!item.current && item.scheme == model.KeySchemeDerived) {
			t.Fatalf("incorrect current key warning for %s", item.id)
		}
		if item.scheme == model.KeySchemeFallback && !slices.Contains(chain.Gaps, "per_node_fallback") {
			t.Fatal("fallback warning lost")
		}
	}
	if f.server.correlationVerified.Load() != 1 || f.server.correlationMismatch.Load() != 1 || f.server.correlationFallback.Load() != 1 {
		t.Fatal("replayed or misclassified bindings were counted")
	}
	w := f.request(t, http.MethodGet, "/metrics", f.admin, nil)
	for _, status := range []string{"current", "fallback", "not_current"} {
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `sahara_control_correlation_bindings_total{status="`+status+`"} 1`) {
			t.Fatal("correlation monitoring unavailable")
		}
	}
}
