package control

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/world"
	"github.com/Coff0xc/sahara/internal/worldruntime"
)

func TestSimulationStatus(t *testing.T) {
	f := newControlFixture(t)
	const path = "/api/v1/simulation-status"
	if response := f.request(t, "GET", path, f.node, nil); response.Code != 401 {
		t.Fatal(response.Code)
	}
	analyst := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Analyst))
	if response := f.request(t, "GET", path, analyst, nil); response.Code != 403 {
		t.Fatal(response.Code)
	}
	publisher := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Publisher))
	if response := f.request(t, "GET", path, publisher, nil); response.Code != 200 || !strings.Contains(response.Body.String(), "disabled") {
		t.Fatal(response.Code, response.Body.String())
	}
	for _, query := range []string{"?root=x", "?before=0", "?before=1&before=2", "?before=-2"} {
		if response := f.request(t, "GET", path+query, f.admin, nil); response.Code != 422 {
			t.Fatal(query, response.Code)
		}
	}
	dir, err := privatefile.MkdirTemp(t.TempDir(), "sim-")
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "runtime")
	f.server.Config.WorldRuntimeRoot = root
	if response := f.request(t, "GET", path, f.admin, nil); response.Code != 503 || strings.Contains(response.Body.String(), dir) {
		t.Fatal(response.Code, response.Body.String())
	}
	ctx := t.Context()
	if err := worldruntime.Init(ctx, root); err != nil {
		t.Fatal(err)
	}
	db, err := worldruntime.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	digest := strings.Repeat("c", 64)
	row := worldruntime.Instance{ID: "paper", ResourceID: "purchase", WorldID: "world-paper", GenesisSHA256: digest, Desired: "running"}
	now := time.Now()
	plan, err := worldruntime.Prepare(worldruntime.Plan{Version: 1, Generation: 1, CatalogSHA256: digest, ExecutableSHA256: digest, ExpiresUnix: now.Unix() + 300, MaxRunning: 1, Instances: []worldruntime.Instance{row}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Apply(ctx, plan, plan.SHA256, now); err != nil {
		t.Fatal(err)
	}
	epoch, err := db.BeginEpoch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	proof := world.LedgerVerification{WorldID: row.WorldID, GenesisSHA256: digest, StateSHA256: digest, HeadSHA256: digest}
	for i := int64(0); i < 18; i++ {
		proof.Revision, proof.Events = i, i
		if err := db.Record(ctx, worldruntime.Observation{InstanceID: row.ID, ResourceID: row.ResourceID, WorldID: row.WorldID, GenesisSHA256: digest,
			Generation: 1, Epoch: epoch, Phase: "ready", Reason: "actual-verified", Address: "127.0.0.1:23456", ObservedAtMS: now.UnixMilli() - 18 + i, Verification: &proof}); err != nil {
			t.Fatal(err)
		}
	}
	read := func(query string) simulationSnapshot {
		t.Helper()
		response := f.request(t, "GET", path+query, f.admin, nil)
		var data simulationSnapshot
		if response.Code != 200 || response.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(response.Body.Bytes(), &data) != nil {
			t.Fatal(response.Code, response.Body.String())
		}
		for _, s := range []string{"127.0.0.1", digest, "address", dir, "executable", "genesis"} {
			if strings.Contains(response.Body.String(), s) {
				t.Fatal("unexpected runtime details")
			}
		}
		return data
	}
	data := read("")
	if data.State != "offline" || data.ControllerHeld || len(data.Instances) != 1 || data.Instances[0].Effective != "unobserved" ||
		data.Instances[0].Reason != "controller-absent" || data.Instances[0].Watermark == nil || *data.Instances[0].Watermark != 17 ||
		len(data.Transitions) != 16 || data.Transitions[0].Sequence != 18 || data.OlderBefore != 3 {
		t.Fatalf("unexpected runtime status %+v", data)
	}
	if older := read("?before=3"); len(older.Transitions) != 2 || older.Transitions[0].Sequence != 2 || older.OlderBefore != 0 {
		t.Fatal(older)
	}
}
