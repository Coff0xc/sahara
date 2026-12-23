//go:build linux && amd64

package hivm

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPoolLedgerPersistenceAndFingerprint(t *testing.T) {
	manager, _, _, _ := poolTestManager()
	configID, err := poolConfigID(manager.cfg)
	if err != nil {
		t.Fatal(err)
	}
	manager.state.ConfigSHA256 = configID
	path := filepath.Join(t.TempDir(), poolLedgerName)
	manager.save = func(state poolState) error { return storePoolState(path, state) }
	if err := manager.enable(t.Context()); err != nil {
		t.Fatal(err)
	}
	lease := poolAssertDecision(t, manager, poolTestRequest("example"), "isolated", "lease_active").Lease
	loaded, err := loadPoolState(path, manager.cfg, configID)
	if err != nil || len(loaded.Leases) != 1 || loaded.Leases[0].ID != lease.ID {
		t.Fatalf("persisted lease was not reconstructed: %+v, %v", loaded, err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("ledger has unexpected mode: %v, %v", info, err)
	}
	if _, err := loadPoolState(path, manager.cfg, strings.Repeat("c", 64)); err == nil {
		t.Fatal("loaded the ledger under a different approved configuration")
	}
	loaded.Leases = append(loaded.Leases, loaded.Leases[0])
	if err := storePoolState(path, loaded); err != nil {
		t.Fatal(err)
	}
	if _, err := loadPoolState(path, manager.cfg, configID); err == nil {
		t.Fatal("loaded a ledger with duplicate leases")
	}
}

func TestPoolManifestAndUnitAreRestricted(t *testing.T) {
	cfg := poolTestConfig()
	lease := PoolLease{ID: strings.Repeat("1", 32), Request: poolTestRequest("example"), Expires: time.Now().Add(time.Minute)}
	base := filepath.Join(cfg.StateDir, "lease-"+lease.ID)
	data, err := poolFirecrackerConfig(base, lease, true)
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]json.RawMessage
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	if len(manifest) != 3 || manifest["boot-source"] == nil || manifest["machine-config"] == nil || manifest["drives"] == nil {
		t.Fatalf("manifest contains unexpected devices or metadata: %s", data)
	}
	if !strings.Contains(string(manifest["drives"]), `"is_read_only":true`) ||
		!strings.Contains(string(manifest["boot-source"]), filepath.Join(base, "initrd")) {
		t.Fatalf("manifest lost read-only storage or pinned boot source: %s", data)
	}
	args := poolSystemdArguments(cfg, lease, base, 4321, 58)
	for _, expected := range []string{
		"--no-api", "--slice=saharahivm.slice", "--property=RuntimeMaxSec=58s", "--property=MemoryMax=192M",
		"--property=CPUQuota=100%", "--property=TasksMax=128", "--property=User=61234", "--property=Group=61234",
		"--property=SupplementaryGroups=4321", "--property=PrivateNetwork=yes", "--property=NoNewPrivileges=yes",
		"--property=RestrictAddressFamilies=AF_UNIX", "--property=DeviceAllow=/dev/kvm rw",
		"--property=StandardInput=null", "--property=StandardOutput=null",
	} {
		if !slices.Contains(args, expected) {
			t.Errorf("missing required unit argument %q", expected)
		}
	}
}

func TestPoolDestroyEvidenceParsing(t *testing.T) {
	status, exact := parsePoolUnitStatus("LoadState=not-found\nActiveState=inactive\nControlGroup=\n")
	if !exact || status.load != "not-found" || status.active != "inactive" || status.cgroup != "" {
		t.Fatalf("valid absence report rejected: %+v", status)
	}
	for _, malformed := range []string{
		"LoadState=not-found\nActiveState=inactive\n",
		"LoadState=not-found\nActiveState=inactive\nControlGroup=\nLoadState=loaded",
		"LoadState=broken\nActiveState=inactive\nControlGroup=\n",
	} {
		if _, ok := parsePoolUnitStatus(malformed); ok {
			t.Errorf("accepted ambiguous unit state %q", malformed)
		}
	}
	if !hasEmptyPoolCgroup([]byte("populated 0\nfrozen 0\n")) ||
		hasEmptyPoolCgroup([]byte("populated 1\nfrozen 0\n")) ||
		hasEmptyPoolCgroup([]byte("frozen 0\n")) {
		t.Fatal("cgroup population proof was not fail-closed")
	}
}

func TestPoolVerifiesCgroupLimits(t *testing.T) {
	group := t.TempDir()
	lease := PoolLease{Request: poolTestRequest("example")}
	limits := map[string]string{
		"memory.max":      "201326592\n",
		"memory.swap.max": "0\n",
		"pids.max":        "128\n",
		"cpu.max":         "100000 100000\n",
	}
	for name, value := range limits {
		if err := os.WriteFile(filepath.Join(group, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := verifyPoolCgroup(group, lease); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(group, "cpu.max"), []byte("max 100000\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := verifyPoolCgroup(group, lease); err == nil {
		t.Fatal("unlimited CPU quota was accepted")
	}
}

func TestPoolDisarmsQueuedStartBeforeRetiringStage(t *testing.T) {
	stage := filepath.Join(t.TempDir(), "lease")
	if err := os.Mkdir(stage, 0700); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(stage, "firecracker")
	if err := os.WriteFile(executable, []byte("synthetic VMM fixture"), 0500); err != nil {
		t.Fatal(err)
	}
	rootfs := filepath.Join(stage, "rootfs")
	if err := os.WriteFile(rootfs, []byte("synthetic image fixture"), 0400); err != nil {
		t.Fatal(err)
	}
	unverified := errors.New("stop proof unavailable")
	proveStillStopped := func() error {
		if _, err := os.Open(executable); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a delayed start could still open the VMM executable: %v", err)
		}
		if _, err := os.Stat(rootfs); err != nil {
			t.Fatalf("stage was removed before the stop proof: %v", err)
		}
		return unverified
	}
	if err := destroyPoolStage(stage, proveStillStopped); !errors.Is(err, unverified) {
		t.Fatalf("unverified stop did not prevent cleanup completion: %v", err)
	}
	if err := destroyPoolStage(stage, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stage); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("verified cleanup left a private stage: %v", err)
	}
}

func TestCaseReplayUsesReadOnlyDriveWithoutNetwork(t *testing.T) {
	lease := PoolLease{Request: PoolRequest{CaseReplay: true, VCPUs: 1, MemoryMiB: 128}}
	body, err := poolFirecrackerConfig("/var/lib/sahara-test", lease, false)
	if err != nil {
		t.Fatal(err)
	}
	var configuration struct {
		Drives []struct {
			ID   string `json:"drive_id"`
			Root bool   `json:"is_root_device"`
			Read bool   `json:"is_read_only"`
		} `json:"drives"`
	}
	if err := json.Unmarshal(body, &configuration); err != nil {
		t.Fatal(err)
	}
	if len(configuration.Drives) != 2 || configuration.Drives[1].ID != "case-input" ||
		configuration.Drives[1].Root || !configuration.Drives[1].Read ||
		strings.Contains(string(body), "network-interfaces") || strings.Contains(string(body), "vsock") {
		t.Fatalf("unexpected isolated case configuration: %s", body)
	}
}

func TestScopedReplayAddsOnlyFixedResultDevice(t *testing.T) {
	lease := PoolLease{ID: strings.Repeat("e", 32), Request: replayRequest()}
	stage := "/var/lib/sahara-test/lease-" + lease.ID
	wire, err := poolFirecrackerConfig(stage, lease, false)
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Boot struct {
			Args string `json:"boot_args"`
		} `json:"boot-source"`
		Drives []struct {
			ID       string `json:"drive_id"`
			ReadOnly bool   `json:"is_read_only"`
			Cache    string `json:"cache_type"`
		} `json:"drives"`
	}
	if err := json.Unmarshal(wire, &config); err != nil {
		t.Fatal(err)
	}
	if len(config.Drives) != 3 || !config.Drives[0].ReadOnly || !config.Drives[1].ReadOnly ||
		config.Drives[2].ID != "case-result" || config.Drives[2].ReadOnly || config.Drives[2].Cache != "Writeback" ||
		!strings.Contains(config.Boot.Args, " sahara.case_replay=1") ||
		strings.Contains(string(wire), "network-interfaces") || strings.Contains(string(wire), "vsock") {
		t.Fatalf("invalid scoped guest configuration: %s", wire)
	}
	var writable []string
	for _, arg := range poolSystemdArguments(poolTestConfig(), lease, stage, 61, 15) {
		if path, ok := strings.CutPrefix(arg, "--property=ReadWritePaths="); ok {
			writable = append(writable, path)
		}
	}
	if len(writable) != 1 || writable[0] != stage+"/"+caseResultName {
		t.Fatalf("service authorized unexpected write paths: %v", writable)
	}
}
