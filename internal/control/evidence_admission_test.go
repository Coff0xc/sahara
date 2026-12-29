package control

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/fernet"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/google/uuid"
)

func TestEvidenceAdmissionWindowPreservesRetainedReplay(t *testing.T) {
	f := newControlFixture(t)
	key, err := f.server.Registry.EvidenceKey(t.Context(), "edge-01")
	if err != nil {
		t.Fatal(err)
	}
	cryptoKey, err := fernet.ParseKey(key)
	if err != nil {
		t.Fatal(err)
	}
	observed := time.Now().Add(-48 * time.Hour)
	withTime := func(obs model.Observation, when time.Time) model.Observation {
		t.Helper()
		opened, err := evidence.Open(key, obs.Evidence)
		if err != nil {
			t.Fatal(err)
		}
		opened.ObservedAt = model.Epoch(when)
		raw, err := json.Marshal(opened)
		if err != nil {
			t.Fatal(err)
		}
		obs.Evidence, err = cryptoKey.Encrypt(raw)
		if err != nil {
			t.Fatal(err)
		}
		return obs
	}
	httpObservation := func(when time.Time) model.Observation {
		t.Helper()
		obs := model.Observation{EventID: uuid.New(), SensorID: "edge-01-http",
			SessionKey: strings.Repeat("b", 64), PeerRef: strings.Repeat("c", 24),
			Transport: "http", Target: "root", Method: "GET", Signals: []model.Signal{}}
		var err error
		obs.Evidence, err = evidence.Capture(key, "192.0.2.9", obs.Transport, "fixture", "fixture", obs.EventID, obs.SensorID, nil)
		if err != nil {
			t.Fatal(err)
		}
		return withTime(obs, when)
	}
	sshObservation := func(when time.Time) model.Observation {
		return withTime(controlLifecycleObservation(t, f, "192.0.2.9", uuid.NewString(), "connected"), when)
	}
	send := func(obs model.Observation, status int) {
		t.Helper()
		w := f.request(t, http.MethodPost, "/internal/v1/interact", f.node, obs)
		if w.Code != status || (status == http.StatusConflict && !strings.Contains(w.Body.String(), "evidence_outside_admission_window")) {
			t.Fatalf("evidence admission: %d, want %d", w.Code, status)
		}
	}
	oldHTTP, oldSSH := httpObservation(observed), sshObservation(observed)
	// Historical queues remain compatible by default.
	send(oldHTTP, http.StatusOK)
	send(oldSSH, http.StatusOK)
	f.server.Config.EvidenceAdmissionDays = 1
	// A previously committed receipt remains valid even after a policy change.
	send(oldHTTP, http.StatusOK)
	send(oldSSH, http.StatusOK)
	send(httpObservation(observed), http.StatusConflict)
	send(sshObservation(observed), http.StatusConflict)
	send(httpObservation(time.Now().Add(time.Hour)), http.StatusConflict)
	send(httpObservation(time.Now()), http.StatusOK)
	send(sshObservation(time.Now()), http.StatusOK)
	for _, table := range []string{"events", "ssh_lifecycle"} {
		var count int
		if err := f.server.Store.DB.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&count); err != nil || count != 2 {
			t.Fatalf("freshness policy affected retained or refused events: %s %d %v", table, count, err)
		}
	}
}
