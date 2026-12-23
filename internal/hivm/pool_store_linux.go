//go:build linux && amd64

package hivm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const poolLedgerName = "ledger.json"

func requirePoolRoot() error {
	if os.Geteuid() != 0 {
		return errors.New("the VM pool requires a local root operator")
	}
	return nil
}

func verifyPoolConfigPath(path string) error {
	if err := requirePoolRoot(); err != nil {
		return err
	}
	_, err := trustedPoolPath(path, false)
	return err
}

func trustedPoolPath(path string, directory bool) (fs.FileInfo, error) {
	if !validPoolPath(path) {
		return nil, errors.New("pool path must be absolute and clean")
	}
	var result fs.FileInfo
	for current := path; ; current = filepath.Dir(current) {
		info, err := os.Lstat(current)
		if err != nil {
			return nil, err
		}
		expectedDirectory := current != path || directory
		if info.IsDir() != expectedDirectory || (!expectedDirectory && !info.Mode().IsRegular()) ||
			info.Mode().Perm()&0022 != 0 || info.Sys().(*syscall.Stat_t).Uid != 0 {
			return nil, fmt.Errorf("untrusted pool path %q", current)
		}
		if current == path {
			result = info
		}
		if current == "/" {
			return result, nil
		}
	}
}

func RunPool(ctx context.Context, cfg PoolConfig, action PoolCommand) (any, error) {
	if err := requirePoolRoot(); err != nil {
		return nil, err
	}
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	host := linuxPoolHost{cfg: cfg}
	if action.Name == "check" {
		bytes, err := host.Ready(ctx)
		if err != nil {
			return nil, err
		}
		return PoolCheck{Site: cfg.Site, PrerequisitesReady: true, AssetBytes: bytes}, nil
	}
	configID, err := poolConfigID(cfg)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(cfg.StateDir, poolLedgerName)
	if action.Name == "init" {
		return initPool(cfg, configID, path)
	}
	dir, err := trustedPoolPath(cfg.StateDir, true)
	if err != nil {
		return nil, err
	}
	if dir.Mode().Perm() != 0750 || dir.Sys().(*syscall.Stat_t).Gid != uint32(cfg.RunGID) {
		return nil, errors.New("pool state directory must retain its original permissions and group")
	}
	fd, err := unix.Open(filepath.Join(cfg.StateDir, "lock"), unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_CREAT|unix.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	defer unix.Close(fd)
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) {
			if action.Name == "request" {
				return PoolDecision{Tier: "protocol", Reason: "pool_busy"}, nil
			}
			return nil, errors.New("another pool operation holds the state lock")
		}
		return nil, err
	}
	info, err := trustedPoolPath(path, false)
	if err != nil {
		return nil, err
	}
	if info.Mode().Perm() != 0600 {
		return nil, errors.New("pool ledger must retain mode 0600")
	}
	state, err := loadPoolState(path, cfg, configID)
	if err != nil {
		return nil, err
	}
	manager := poolManager{cfg: cfg, host: host, state: state, now: time.Now, save: func(state poolState) error {
		return storePoolState(path, state)
	}}
	switch action.Name {
	case "status":
	case "request":
		return manager.request(ctx, action.Request)
	case "enable":
		err = manager.enable(ctx)
	case "disable":
		err = manager.disable(ctx)
	case "reconcile":
		err = manager.reconcile(ctx, false)
	case "retire":
		err = manager.retire(ctx, action.LeaseID, action.AfterSHA256)
	default:
		return nil, errors.New("unknown pool command")
	}
	if err != nil {
		return nil, err
	}
	if action.Name != "status" && manager.state.Quarantined {
		return manager.report(), errors.New("pool remains quarantined")
	}
	return manager.report(), nil
}

func initPool(cfg PoolConfig, configID, path string) (PoolReport, error) {
	if _, err := trustedPoolPath(filepath.Dir(cfg.StateDir), true); err != nil {
		return PoolReport{}, err
	}
	if err := os.Mkdir(cfg.StateDir, 0750); err != nil {
		return PoolReport{}, err
	}
	if err := os.Chown(cfg.StateDir, 0, cfg.RunGID); err != nil {
		return PoolReport{}, err
	}
	if err := os.Chmod(cfg.StateDir, 0750); err != nil {
		return PoolReport{}, err
	}
	state := poolState{Version: poolFormat, ConfigSHA256: configID, Refusals: make(map[string]uint64), Leases: []PoolLease{}}
	if err := storePoolState(path, state); err != nil {
		return PoolReport{}, err
	}
	if err := syncPoolDir(filepath.Dir(cfg.StateDir)); err != nil {
		return PoolReport{}, err
	}
	return (&poolManager{cfg: cfg, state: state}).report(), nil
}

func loadPoolState(path string, cfg PoolConfig, configID string) (poolState, error) {
	var state poolState
	raw, err := readPoolFile(path, 32<<20)
	if err != nil {
		return state, err
	}
	if err := decodePoolJSON(raw, &state); err != nil {
		return state, errors.New("pool ledger is malformed")
	}
	if state.Version != poolFormat || state.ConfigSHA256 != configID || state.Refusals == nil ||
		state.Leases == nil || len(state.Leases) > maxRecords || (state.Quarantined && state.Enabled) {
		return state, errors.New("pool ledger version, configuration fingerprint, or status is invalid")
	}
	ids, tasks := make(map[string]bool), make(map[string]bool)
	for _, lease := range state.Leases {
		switch lease.State {
		case "preparing", "running", "finalizing", "quarantined", "destroyed":
		default:
			return state, errors.New("pool ledger contains an unknown lease status")
		}
		if !leaseID.MatchString(lease.ID) || ids[lease.ID] || tasks[lease.Request.Task] ||
			cfg.validateRequest(lease.Request) != nil || !validBootID(lease.BootID) ||
			lease.ImageSHA256 != cfg.RootFS.SHA256 || lease.Seconds != min(lease.Request.Seconds, cfg.MaxIdleSeconds) ||
			lease.Expires.IsZero() || lease.AssetBytes < 1 || lease.AssetBytes > cfg.MaxAssetBytes ||
			len(lease.Events) == 0 || len(lease.Events) > 5 || lease.Events[len(lease.Events)-1].State != lease.State ||
			(lease.AfterSHA256 != "" && !validSHA256(lease.AfterSHA256)) ||
			!lease.validCaseResult() ||
			(lease.State == "quarantined" && !state.Quarantined) {
			return state, errors.New("pool ledger contains an invalid lease")
		}
		ids[lease.ID], tasks[lease.Request.Task] = true, true
	}
	return state, nil
}

func storePoolState(path string, state poolState) error {
	dir := filepath.Dir(path)
	temp, err := os.CreateTemp(dir, ".ledger-")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	enc := json.NewEncoder(temp)
	err = enc.Encode(state)
	if err == nil {
		err = temp.Sync()
	}
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(temp.Name(), path); err != nil {
		return err
	}
	return syncPoolDir(dir)
}

func syncPoolDir(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
