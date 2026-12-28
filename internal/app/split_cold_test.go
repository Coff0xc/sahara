package app

import (
	"database/sql"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/fleet"
	"github.com/Coff0xc/sahara/internal/privatefile"
)

type splitColdResult struct {
	Checkpoint     bool  `json:"controller_checkpoint_verified"`
	Controller     bool  `json:"controller_restored_to_new_directory"`
	Archived       int   `json:"devices_archived_and_verified"`
	Matched        int   `json:"devices_queue_ids_matched_before_start"`
	Rotated        int   `json:"device_authorizations_rotated"`
	SourceIsolated int   `json:"old_registration_hashes_replaced"`
	TimeOffline    int64 `json:"verified_offline_before_center_start_ms"`
}

type splitColdScenario struct {
	config, checkpoint, witness, pin string
	archives                         [2]string
	sha                              [2]string
	fingerprint                      [2]string
	tokenHash                        [2]string
}

func (d *splitDrill) coldCheckpoint(t *testing.T) {
	c := d.cold
	d.result.Phase = "capture_external_custody"
	c.witness = filepath.Join(d.work, "independent.fleet.json")
	output := d.run(t, d.admin.command("witness", "--output", c.witness)...)
	var result struct {
		Digest string `json:"witness_sha256"`
	}
	if json.Unmarshal(output, &result) != nil || len(result.Digest) != 64 {
		t.Fatal("custody receipt")
	}
	c.pin = result.Digest
	c.config = siteSnapshotFolder(t)
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(d.db), ".env"))
	if err != nil || privatefile.WriteExclusive(filepath.Join(c.config, ".env"), raw) != nil {
		t.Fatal("independent control configuration")
	}
	clear(raw)
	d.result.Phase = "checkpoint_before_outage"
	dir := siteSnapshotFolder(t)
	var cp checkpointReport
	if json.Unmarshal(d.run(t, "checkpoint", "--state-dir", filepath.Dir(d.db), "--directory", dir), &cp) != nil || cp.Name == "" || filepath.Base(cp.Name) != cp.Name {
		t.Fatal("checkpoint")
	}
	c.checkpoint = filepath.Join(dir, cp.Name)
	d.run(t, "checkpoint", "--state-dir", c.config, "--verify", c.checkpoint)
	d.result.Cold.Checkpoint = true
	for i, v := range d.devices {
		old, err := openFleetDevice(v.dir, d.admin.identities[i], time.Now())
		if err != nil {
			t.Fatal("initial enrollment")
		}
		c.fingerprint[i] = old.receipt.HostKey
		c.tokenHash[i] = fleet.SHA256([]byte(old.bundle.SensorToken))
	}
}

func (d *splitDrill) coldRestore(t *testing.T, down time.Time) {
	c, r := d.cold, d.result.Cold
	d.result.Phase = "cold_stop_devices"
	for _, v := range d.devices {
		if !v.child.kill() {
			t.Fatal("collector stop")
		}
	}
	for i, v := range d.devices {
		d.result.Phase = "cold_verify_stopped_devices"
		args := []string{"fleet", "doctor", "--node", v.dir, "--key", v.key}
		if !cleanLocalDatabase(v.path) {
			args = append(args, "--recover")
		}
		var state fleetDeviceReport
		if json.Unmarshal(d.run(t, args...), &state) != nil || state.Pending["sensor"].Ordinary != int64(len(v.ids)) {
			t.Fatal("final queue verification")
		}
		v.stats.Recovered += state.Recovered
		d.result.Phase = "cold_verify_archive"
		c.archives[i] = filepath.Join(d.work, v.node+".tar.age")
		var report fleetColdReport
		if json.Unmarshal(d.run(t, "fleet", "backup", "--node", v.dir, "--key", v.key, "--archive", c.archives[i]), &report) != nil || report.State != "verified" || report.Started || len(report.Archive) != 64 {
			t.Fatal("cold backup")
		}
		c.sha[i] = report.Archive
		if json.Unmarshal(d.run(t, "fleet", "verify-backup", "--archive", c.archives[i], "--confirm-sha256", c.sha[i], "--key", v.key, "--id", v.node, "--directory", d.admin.dir, "--ca-file", d.admin.caFile, "--origin", d.admin.origin), &report) != nil ||
			report.State != "verified" || report.Started || report.Pending["sensor"].Ordinary != int64(len(v.ids)) || report.Pending["terminal"] != (fleetQueueDepth{}) || len(report.Pending) != 2 {
			t.Fatal("independent backup rehearsal")
		}
		r.Archived++
		// Every post-outage process gets a new root. Neither old device is used
		// as the source of any credential or queue during restoration.
		v.dir = filepath.Join(d.work, "recovered-"+v.node)
		v.path = filepath.Join(v.dir, "sensor", "outbox.db")
	}
	d.offline(t)
	d.result.Phase = "cold_restore_controller"
	newRoot := filepath.Join(d.work, "replacement-control")
	d.run(t, "checkpoint", "--state-dir", c.config, "--verify", c.checkpoint, "--restore-to", newRoot)
	env, err := os.ReadFile(filepath.Join(c.config, ".env"))
	if err != nil || privatefile.WriteExclusive(filepath.Join(newRoot, ".env"), env) != nil {
		t.Fatal("restored controller configuration")
	}
	clear(env)
	if d.centerArgs[3] != filepath.Dir(d.db) || d.centerArgs[3] == newRoot {
		t.Fatal("controller isolation")
	}
	d.centerArgs[3] = newRoot
	d.db = filepath.Join(newRoot, "control.db")
	d.offline(t)
	r.TimeOffline = time.Since(down).Milliseconds()
	r.Controller = true
}

func (d *splitDrill) coldAuthorize(t *testing.T, warm map[string]string) {
	d.result.Phase = "cold_validate_restored_center"
	current, dup, ok := d.events()
	if !ok || dup != 0 || !maps.Equal(current, warm) {
		t.Fatal("restored control event set")
	}
	c, r := d.cold, d.result.Cold
	for i, v := range d.devices {
		d.result.Phase = "cold_authorize_replacement"
		var report fleetColdReport
		if json.Unmarshal(d.run(t, d.admin.command("restore", "--key", v.key, "--node", v.dir, "--id", v.node, "--archive", c.archives[i], "--confirm-sha256", c.sha[i], "--witness", c.witness, "--witness-sha256", c.pin, "--confirm-isolated-current")...), &report) != nil ||
			report.State != "authorized" || report.Version != 2 || report.HostKey == "" || report.HostKey == c.fingerprint[i] || report.Started || report.Archive != c.sha[i] {
			t.Fatal("verified conditional takeover")
		}
		r.Rotated++
		replacement, err := openFleetDevice(v.dir, d.admin.identities[i], time.Now())
		if err != nil {
			t.Fatal("invalid restored registration")
		}
		digest := fleet.SHA256([]byte(replacement.bundle.SensorToken))
		if digest == c.tokenHash[i] || !splitRead(d.ctx, d.db, func(tx *sql.Tx) bool {
			var n int
			return tx.QueryRowContext(d.ctx, `SELECT count(*) FROM nodes WHERE id=? AND version=2 AND revoked=0 AND token_hash=? AND NOT EXISTS (SELECT 1 FROM nodes WHERE token_hash=?)`, v.node, digest, c.tokenHash[i]).Scan(&n) == nil && n == 1
		}) {
			t.Fatal("old registration not isolated")
		}
		r.SourceIsolated++
		after, ok := d.queue(v)
		if !ok || !maps.Equal(after, v.ids) || v.stats.Refusals != 0 {
			t.Fatal("cold event set differs")
		}
		r.Matched++
	}
	d.result.Phase = "start_restored_collectors"
	for _, v := range d.devices {
		v.child = d.launch(t, "fleet", "serve", "sensor", "--node", v.dir, "--key", v.key)
		d.wait(t, 14*time.Second, func() bool { return v.owns() })
	}
}
