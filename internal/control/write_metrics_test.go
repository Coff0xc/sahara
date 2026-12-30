package control

import (
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/google/uuid"
)

func TestControlWriteTimingReportsRealCommits(t *testing.T) {
	f := newControlFixtureWithConfig(t, func(cfg *config.Config) { cfg.RecoveryReplica = filepath.Join(t.TempDir(), "secondary.db") })
	read := func() map[string]uint64 {
		t.Helper()
		body := f.request(t, http.MethodGet, "/metrics", f.admin, nil)
		if body.Code != 200 {
			t.Fatal(body.Code)
		}
		out := map[string]uint64{}
		for _, line := range strings.Split(body.Body.String(), "\n") {
			key, number, ok := strings.Cut(line, " ")
			if !ok || !strings.HasPrefix(key, "sahara_control_") ||
				(!strings.HasSuffix(key, "_total") && !strings.HasSuffix(key, "_seconds_count") &&
					!strings.HasSuffix(key, `_seconds_bucket{le="+Inf"}`) && !strings.HasPrefix(key, "sahara_control_db_pool_connections_")) {
				continue
			}
			if _, exists := out[key]; exists {
				t.Fatal("duplicate metric", key)
			}
			value, err := strconv.ParseUint(number, 10, 64)
			if err != nil {
				t.Fatal(key, err)
			}
			out[key] = value
		}
		return out
	}
	before := read()
	input := model.Observation{EventID: uuid.New(), SensorID: "edge-01-http", SessionKey: strings.Repeat("a", 64),
		PeerRef: strings.Repeat("e", 24), Transport: "http", Target: "root", Method: "GET", Respond: true}
	for range 2 {
		if response := f.request(t, http.MethodPost, "/internal/v1/interact", f.node, input); response.Code != 200 {
			t.Fatalf("ingest or replay failed: %d", response.Code)
		}
	}
	after := read()
	for _, key := range []string{"ingest_groups", "ingest_items", "ingest_wait_nanoseconds", "ingest_canceled_queued", "write_starts", "write_apply_nanoseconds", "write_manifest_nanoseconds", "write_commit_attempts", "write_commit_nanoseconds", "db_pool_waits", "db_pool_wait_nanoseconds", "checkpoint_primary_tail_runs", "checkpoint_replica_background_nanoseconds", "scheduler_samples", "gc_cycles"} {
		key = "sahara_control_" + key + "_total"
		if v, ok := after[key]; !ok || v < before[key] {
			t.Fatalf("missing or regressed %s", key)
		}
	}
	for name, delta := range map[string]uint64{"ingest_items": 2, "ingest_groups": 2, "write_commit_attempts": 1} {
		key := "sahara_control_" + name + "_total"
		if after[key]-before[key] != delta {
			t.Errorf("%s: got delta %d, want %d", key, after[key]-before[key], delta)
		}
	}
	for _, stage := range []string{"ingest_wait", "write_mutex", "write_begin", "write_apply", "write_manifest", "write_commit"} {
		key := "sahara_control_" + stage + "_seconds"
		count, found := after[key+"_count"]
		infinite, hasBucket := after[key+`_bucket{le="+Inf"}`]
		if !found || !hasBucket || count < before[key+"_count"] || count != infinite {
			t.Fatalf("invalid latency histogram %s: count=%d bucket=%d", stage, count, infinite)
		}
	}
	for stage, delta := range map[string]uint64{"ingest_wait": 2, "write_commit": 1} {
		key := "sahara_control_" + stage + "_seconds_count"
		if after[key]-before[key] != delta {
			t.Errorf("%s: got delta %d, want %d", key, after[key]-before[key], delta)
		}
	}
	const pool = "sahara_control_db_pool_connections_"
	for _, state := range []string{"max", "open", "in_use", "idle"} {
		if _, ok := after[pool+state]; !ok {
			t.Fatalf("missing pool gauge %s", state)
		}
	}
	if after[pool+"max"] == 0 || after[pool+"open"] > after[pool+"max"] ||
		after[pool+"open"] != after[pool+"in_use"]+after[pool+"idle"] {
		t.Fatalf("inconsistent database pool readings: %+v", after)
	}
}
