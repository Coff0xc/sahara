package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/delivery"
	"github.com/Coff0xc/sahara/internal/fleet"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/google/uuid"
)

func TestFleetColdRecovery(t *testing.T) {
	f := newAdminFixture(t)
	hub := f.start(t)
	digest := strings.TrimSpace(f.run(t, true, "prepare"))
	f.run(t, true, "activate", "--confirm-sha256", digest)
	b, err := f.load()
	if err != nil {
		t.Fatal(err)
	}
	item := b.Nodes[0]
	key := filepath.Join(f.root, item.ID+".key")
	source := filepath.Join(f.root, "first")
	ports := wizardSite(t)
	testFleetCLI(t, true, "install", "--key", key, "--node", source, "--bundle", filepath.Join(f.dir, fleetDeliveryFile(item.ID)), "--sha256", item.SHA256, "--id", item.ID, "--origin", f.origin, "--http-port", strconv.Itoa(ports.HTTP), "--ssh-port", strconv.Itoa(ports.SSH))
	original, err := openFleetDevice(source, f.identities[0], time.Now())
	if err != nil {
		t.Fatal(err)
	}
	// Exercise the second queue with a local, synthetic lifecycle record.
	// The independent split drill obtains HTTP rows through real processes.
	terminalPath := filepath.Join(source, "terminal", fleetQueue("terminal"))
	queue, err := delivery.OpenOutbox(t.Context(), terminalPath, 100)
	if err != nil {
		t.Fatal(err)
	}
	observed := model.Observation{EventID: uuid.New(), SensorID: item.ID + "-ssh", SessionKey: strings.Repeat("a", 64),
		PeerRef: strings.Repeat("b", 24), Transport: "ssh", Target: "ssh_connection", Method: "SSH", Signals: []model.Signal{},
		Lifecycle: &model.SSHLifecycle{ConnectionID: uuid.NewString(), Stage: "connected"}}
	if err := queue.Put(t.Context(), observed); err != nil {
		t.Fatal(err)
	}
	if err := queue.Close(); err != nil {
		t.Fatal(err)
	}
	wantQueue := mustColdRead(t, terminalPath)
	witness := func(name string) (string, string) {
		path := filepath.Join(f.root, name+".fleet.json")
		body := f.run(t, true, "witness", "--output", path)
		var out struct {
			Digest string `json:"witness_sha256"`
		}
		if json.Unmarshal([]byte(body), &out) != nil || len(out.Digest) != 64 {
			t.Fatal("invalid witness")
		}
		return path, out.Digest
	}
	stale, oldPin := witness("superseded")
	custody, pin := witness("latest")
	archive := filepath.Join(f.root, "queue.tar.age")
	backup := []string{"backup", "--key", key, "--node", source, "--archive", archive}
	unlock, err := original.lock("terminal")
	if err != nil {
		t.Fatal(err)
	}
	testFleetCLI(t, false, backup...)
	unlock()
	var stored fleetColdReport
	if json.Unmarshal(testFleetCLI(t, true, backup...), &stored) != nil || stored.State != "verified" || stored.Started || len(stored.Archive) != 64 || len(stored.Pending) != 2 {
		t.Fatal("bad backup")
	}
	testFleetCLI(t, false, backup...)
	raw, err := os.ReadFile(archive)
	if err != nil || fleet.SHA256(raw) != stored.Archive || bytes.Contains(raw, []byte(item.ID)) || bytes.Contains(raw, []byte(original.bundle.SensorToken)) {
		t.Fatal("archive confidentiality")
	}
	verify := func(path, hash, identity string, ok bool) {
		testFleetCLI(t, ok, "verify-backup", "--origin", f.origin, "--ca-file", f.caFile, "--directory", f.dir, "--key", identity, "--archive", path, "--confirm-sha256", hash, "--id", item.ID)
	}
	verify(archive, stored.Archive, key, true)
	verify(archive, strings.Repeat("0", 64), key, false)
	verify(archive, stored.Archive, filepath.Join(f.root, b.Nodes[1].ID+".key"), false)
	raw[len(raw)-1] ^= 1
	damaged := f.put(t, "damaged.tar.age", raw)
	verify(damaged, fleet.SHA256(raw), key, false)
	target := filepath.Join(f.root, "restored")
	flags := func(root, path, digest string) []string {
		return []string{"--node", root, "--archive", archive, "--key", key, "--id", item.ID, "--witness", path, "--witness-sha256", digest, "--confirm-sha256", stored.Archive, "--confirm-isolated-current"}
	}
	f.run(t, false, "restore", flags(target, stale, oldPin)...)
	f.run(t, false, "restore", flags(target, custody, oldPin)...)
	incomplete := flags(target, custody, pin)
	f.run(t, false, "restore", incomplete[:len(incomplete)-1]...)
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatal("failed recovery published destination")
	}
	var restored fleetColdReport
	if json.Unmarshal([]byte(f.run(t, true, "restore", incomplete...)), &restored) != nil || restored.HostKey == original.receipt.HostKey || restored.Version != 2 || restored.State != "authorized" || restored.Started {
		t.Fatal("new approval")
	}
	got, err := openFleetDevice(target, f.identities[0], time.Now())
	if restored.Pending["terminal"].Lifecycle != 1 || stored.Pending["terminal"].Lifecycle != 1 ||
		!bytes.Equal(wantQueue, mustColdRead(t, filepath.Join(target, "terminal", fleetQueue("terminal")))) {
		t.Fatal("terminal lifecycle queue differed across recovery")
	}
	if err != nil || got.bundle.SensorToken == original.bundle.SensorToken {
		t.Fatal("invalid replacement", err)
	}
	if !fleetReplacementMatches(original, got, stored.Archive) {
		t.Fatal("local replacement identity verification disagrees with recovery")
	}
	for _, alter := range []func(*fleetDevice){
		func(d *fleetDevice) { d.bundle.PersonaSeed = "different" },
		func(d *fleetDevice) { d.bundle.CorrelationKey = "different" },
		func(d *fleetDevice) { d.bundle.EvidenceKey = "different" },
		func(d *fleetDevice) { d.bundle.CA = []byte("different") },
		func(d *fleetDevice) { d.receipt.Initial = strings.Repeat("0", 64) },
	} {
		changed := got
		alter(&changed)
		if fleetReplacementMatches(original, changed, stored.Archive) {
			t.Fatal("changed replacement static identity accepted")
		}
	}
	if _, ok, err := hub.Registry.Authenticate(t.Context(), original.bundle.SensorToken); err != nil || ok {
		t.Fatal("old registration remains active")
	}
	if id, ok, err := hub.Registry.Authenticate(t.Context(), got.bundle.SensorToken); err != nil || !ok || id.ID != item.ID {
		t.Fatal("no active replacement")
	}
	if _, err := fleet.Open(mustColdRead(t, filepath.Join(target, fleetNodeBundle)), f.identities[0], got.receipt.SHA256, item.ID, b.Origin, time.Now()); err == nil {
		t.Fatal("candidate accepted as enrollment")
	}
	f.run(t, false, "restore", flags(filepath.Join(f.root, "duplicate"), custody, pin)...)
	// Simulate interruption after the hub committed but before final receipt.
	marker := filepath.Join(target, fleetAuthorized)
	if os.Rename(marker, filepath.Join(f.root, "saved-approval")) != nil {
		t.Fatal("pending marker")
	}
	testFleetCLI(t, false, "doctor", "--node", target, "--key", key)
	pending, err := openFleetTarget(target, f.identities[0], time.Now(), true)
	if err != nil {
		t.Fatal(err)
	}
	bundlePath := filepath.Join(target, fleetNodeBundle)
	sealed := mustColdRead(t, bundlePath)
	changed := bytes.Clone(sealed)
	changed[len(changed)-1] ^= 1
	if os.WriteFile(bundlePath, changed, 0600) != nil || pending.unchanged() {
		t.Fatal("changed candidate enrollment accepted after opening the pending device")
	}
	if os.WriteFile(bundlePath, sealed, 0600) != nil {
		t.Fatal("cannot restore synthetic pending bundle")
	}
	f.run(t, true, "finish", incomplete...)
	testFleetCLI(t, true, "doctor", "--node", target, "--key", key)
	if os.Rename(marker, filepath.Join(f.root, "saved-recheck")) != nil {
		t.Fatal("pending marker")
	}
	if _, err := hub.Registry.Credential(t.Context(), item.ID, 2, false); err != nil {
		t.Fatal(err)
	}
	f.run(t, false, "finish", incomplete...)
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("revoked pending install unlocked")
	}
	if _, ok, err := hub.Registry.Authenticate(t.Context(), got.bundle.SensorToken); err != nil || ok {
		t.Fatal("revoked node reactivated")
	}
	if healthy, err := hub.Store.VerifyAudit(t.Context()); err != nil || !healthy {
		t.Fatal("broken recovery audit")
	}
}

func mustColdRead(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
