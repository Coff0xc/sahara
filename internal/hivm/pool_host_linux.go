//go:build linux && amd64

package hivm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	poolSlice  = "saharahivm.slice"
	systemctl  = "/usr/bin/systemctl"
	systemdRun = "/usr/bin/systemd-run"
	kvmPath    = "/dev/kvm"
)

var bootIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

type linuxPoolHost struct{ cfg PoolConfig }

type poolAsset struct {
	PoolArtifact
	name string
	mode os.FileMode
}

func (h linuxPoolHost) assets() []poolAsset {
	assets := []poolAsset{
		{h.cfg.Firecracker, "firecracker", 0550},
		{h.cfg.Kernel, "kernel", 0440},
		{h.cfg.RootFS, "rootfs", 0440},
	}
	if h.cfg.Initrd != nil {
		assets = append(assets, poolAsset{*h.cfg.Initrd, "initrd", 0440})
	}
	return assets
}

func (h linuxPoolHost) Ready(ctx context.Context) (int64, error) {
	if err := requirePoolRoot(); err != nil {
		return 0, err
	}
	if _, err := poolKVMGroup(); err != nil {
		return 0, err
	}
	uid := strconv.Itoa(h.cfg.RunUID)
	account, err := user.LookupId(uid)
	if err != nil || account.Gid != strconv.Itoa(h.cfg.RunGID) {
		return 0, errors.New("pool UID and GID must identify a dedicated local account")
	}
	controllers, err := readPoolFile("/sys/fs/cgroup/cgroup.controllers", 4096)
	if err != nil {
		return 0, errors.New("pool requires cgroup v2")
	}
	available := make(map[string]bool)
	for _, name := range strings.Fields(string(controllers)) {
		available[name] = true
	}
	if !available["cpu"] || !available["memory"] || !available["pids"] {
		return 0, errors.New("pool requires the CPU, memory, and PID cgroup controllers")
	}
	line, err := poolSystemd(ctx, systemctl, "show", "--property=SystemState", "--value")
	systemState := strings.TrimSpace(line)
	if err != nil || (systemState != "running" && systemState != "degraded") {
		return 0, errors.New("systemd system manager is unavailable")
	}
	var assetBytes int64
	for _, asset := range h.assets() {
		info, err := trustedPoolPath(asset.Path, false)
		if err != nil {
			return 0, err
		}
		if info.Size() < 1 || info.Size() > h.cfg.MaxAssetBytes-assetBytes {
			return 0, errors.New("approved artifacts exceed the configured staging capacity")
		}
		assetBytes += info.Size()
	}
	return assetBytes, nil
}

func poolKVMGroup() (uint32, error) {
	info, err := os.Lstat(kvmPath)
	if err != nil || info.Mode()&(os.ModeDevice|os.ModeCharDevice) != os.ModeDevice|os.ModeCharDevice ||
		info.Mode().Perm()&0060 != 0060 || info.Mode().Perm()&0002 != 0 || info.Sys().(*syscall.Stat_t).Uid != 0 ||
		info.Sys().(*syscall.Stat_t).Gid == 0 {
		return 0, errors.New("pool requires /dev/kvm with a dedicated group and read/write access")
	}
	fd, err := unix.Open(kvmPath, unix.O_RDWR|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return 0, errors.New("opening /dev/kvm failed")
	}
	defer unix.Close(fd)
	const kvmGetAPIVersion = 0xae00
	version, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), kvmGetAPIVersion, 0)
	if errno != 0 || version != 12 {
		return 0, errors.New("unsupported or inaccessible KVM API")
	}
	return info.Sys().(*syscall.Stat_t).Gid, nil
}

func (h linuxPoolHost) BootID() (string, error) {
	data, err := readPoolFile("/proc/sys/kernel/random/boot_id", 128)
	id := strings.TrimSpace(string(data))
	if err != nil || !validBootID(id) {
		return "", errors.New("host boot identifier is unavailable")
	}
	return id, nil
}

func validBootID(id string) bool { return bootIDPattern.MatchString(id) }

func (h linuxPoolHost) stage(lease PoolLease) string {
	return filepath.Join(h.cfg.StateDir, "lease-"+lease.ID)
}

func poolUnit(id string) string { return "sahara-hivm-" + id + ".service" }

func (h linuxPoolHost) Launch(ctx context.Context, lease PoolLease) error {
	kvmGID, err := poolKVMGroup()
	if err != nil {
		return err
	}
	stage := h.stage(lease)
	if err := os.Mkdir(stage, 0700); err != nil {
		return err
	}
	remainingTime := min(time.Until(lease.Expires), time.Duration(lease.Seconds)*time.Second)
	deadline := time.Now().Add(remainingTime)
	stageContext, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	remaining := lease.AssetBytes
	if lease.Request.CaseReplay {
		if err := stageCaseDrive(stage, lease, h.cfg.RunGID); err != nil {
			return err
		}
		remaining -= lease.Request.caseAssetBytes()
	}
	for _, asset := range h.assets() {
		length, err := stagePoolArtifact(stageContext, asset, filepath.Join(stage, asset.name), h.cfg.RunGID, remaining)
		if err != nil {
			return err
		}
		remaining -= length
	}
	if remaining != 0 {
		return errors.New("approved artifact sizes changed during staging")
	}
	config, err := poolFirecrackerConfig(stage, lease, h.cfg.Initrd != nil)
	if err != nil {
		return err
	}
	path := filepath.Join(stage, "vm.json")
	if err := os.WriteFile(path, config, 0600); err != nil {
		return err
	}
	if err := os.Chown(path, 0, h.cfg.RunGID); err != nil {
		return err
	}
	if err := os.Chmod(path, 0440); err != nil {
		return err
	}
	if err := os.Chown(stage, 0, h.cfg.RunGID); err != nil {
		return err
	}
	if err := os.Chmod(stage, 0750); err != nil {
		return err
	}
	seconds := int(time.Until(deadline) / time.Second)
	if seconds < 1 {
		return errors.New("lease elapsed before the microVM could start")
	}
	_, err = poolSystemd(ctx, systemdRun, poolSystemdArguments(h.cfg, lease, stage, kvmGID, seconds)...)
	return err
}

func stagePoolArtifact(ctx context.Context, asset poolAsset, destination string, gid int, limit int64) (int64, error) {
	info, err := trustedPoolPath(asset.Path, false)
	if err != nil {
		return 0, err
	}
	if info.Size() < 1 || info.Size() > limit {
		return 0, errors.New("approved artifact exceeds reserved staging bytes")
	}
	in, err := os.Open(asset.Path)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	out, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return 0, err
	}
	defer out.Close()
	digest := sha256.New()
	reader := poolContextReader{ctx, in}
	n, err := io.Copy(io.MultiWriter(out, digest), io.LimitReader(reader, info.Size()))
	if err != nil {
		return 0, err
	}
	var extra [1]byte
	_, end := reader.Read(extra[:])
	if n != info.Size() || end != io.EOF || hex.EncodeToString(digest.Sum(nil)) != asset.SHA256 {
		return 0, fmt.Errorf("approved artifact %s failed digest verification", asset.name)
	}
	if err := out.Chown(0, gid); err != nil {
		return 0, err
	}
	if err := out.Chmod(asset.mode); err != nil {
		return 0, err
	}
	if err := out.Sync(); err != nil {
		return 0, err
	}
	return n, out.Close()
}

type poolContextReader struct {
	context context.Context
	reader  io.Reader
}

func (r poolContextReader) Read(buf []byte) (int, error) {
	if err := r.context.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(buf)
}

func stageCaseDrive(stage string, lease PoolLease, gid int) error {
	var raw []byte
	var err error
	if lease.Request.replayEnabled() {
		raw, err = caseWorldDrive(lease)
	} else {
		raw, err = newCaseDrive(lease.Request)
	}
	if err != nil {
		return err
	}
	path := filepath.Join(stage, caseDriveName)
	if err := os.WriteFile(path, raw, 0400); err != nil {
		return err
	}
	if err := os.Chown(path, 0, gid); err != nil {
		return err
	}
	if err := os.Chmod(path, 0440); err != nil {
		return err
	}
	if !lease.Request.replayEnabled() {
		return nil
	}
	result := filepath.Join(stage, caseResultName)
	if err := os.WriteFile(result, make([]byte, caseDriveSize), 0600); err != nil {
		return err
	}
	if err := os.Chown(result, 0, gid); err != nil {
		return err
	}
	return os.Chmod(result, 0660)
}

func poolFirecrackerConfig(stage string, lease PoolLease, withInitrd bool) ([]byte, error) {
	bootArgs := "reboot=k panic=1 pci=off root=/dev/vda ro"
	if lease.Request.replayEnabled() {
		bootArgs += " sahara.case_replay=1"
	}
	boot := map[string]any{
		"kernel_image_path": filepath.Join(stage, "kernel"),
		"boot_args":         bootArgs,
	}
	if withInitrd {
		boot["initrd_path"] = filepath.Join(stage, "initrd")
	}
	drives := []map[string]any{{
		"drive_id": "root", "path_on_host": filepath.Join(stage, "rootfs"),
		"is_root_device": true, "is_read_only": true,
	}}
	if lease.Request.CaseReplay {
		drives = append(drives, map[string]any{
			"drive_id": "case-input", "path_on_host": filepath.Join(stage, caseDriveName),
			"is_root_device": false, "is_read_only": true,
		})
	}
	if lease.Request.replayEnabled() {
		drives = append(drives, map[string]any{
			"drive_id": "case-result", "path_on_host": filepath.Join(stage, caseResultName),
			"is_root_device": false, "is_read_only": false, "cache_type": "Writeback",
		})
	}
	return json.Marshal(map[string]any{
		"boot-source": boot,
		"drives":      drives,
		"machine-config": map[string]any{
			"vcpu_count": lease.Request.VCPUs, "mem_size_mib": lease.Request.MemoryMiB, "smt": false,
		},
	})
}

func poolSystemdArguments(cfg PoolConfig, lease PoolLease, stage string, kvmGID uint32, seconds int) []string {
	args := []string{
		"--quiet", "--collect", "--unit=" + poolUnit(lease.ID), "--slice=" + poolSlice,
		"--property=Type=exec", "--property=Restart=no", "--property=TimeoutStopSec=5s", "--property=KillMode=control-group",
		"--property=RuntimeMaxSec=" + strconv.Itoa(seconds) + "s",
		"--property=MemoryMax=" + strconv.Itoa(lease.Request.MemoryMiB+vmOverheadMiB) + "M", "--property=MemorySwapMax=0",
		"--property=CPUQuota=" + strconv.Itoa(lease.Request.VCPUs*100) + "%", "--property=TasksMax=128",
		"--property=User=" + strconv.Itoa(cfg.RunUID), "--property=Group=" + strconv.Itoa(cfg.RunGID),
		"--property=SupplementaryGroups=" + strconv.FormatUint(uint64(kvmGID), 10),
		"--property=NoNewPrivileges=yes", "--property=PrivateTmp=yes", "--property=PrivateNetwork=yes",
		"--property=ProtectSystem=strict", "--property=ProtectHome=yes", "--property=ProtectKernelTunables=yes",
		"--property=ProtectKernelModules=yes", "--property=ProtectControlGroups=yes", "--property=RestrictSUIDSGID=yes",
		"--property=ProtectProc=invisible", "--property=InaccessiblePaths=-/run -/var/log -/var/spool -/var/cache -/media -/mnt -/srv",
		"--property=RestrictNamespaces=yes", "--property=CapabilityBoundingSet=", "--property=DevicePolicy=closed",
		"--property=DeviceAllow=/dev/kvm rw", "--property=RestrictAddressFamilies=AF_UNIX",
		"--property=StandardInput=null", "--property=StandardOutput=null", "--property=StandardError=null",
	}
	if lease.Request.replayEnabled() {
		args = append(args, "--property=ReadWritePaths="+filepath.Join(stage, caseResultName))
	}
	return append(args, "--", filepath.Join(stage, "firecracker"), "--no-api", "--config-file", filepath.Join(stage, "vm.json"))
}

type poolUnitStatus struct {
	load, active, cgroup string
}

func inspectPoolUnit(ctx context.Context, lease PoolLease) (poolUnitStatus, error) {
	unit := poolUnit(lease.ID)
	out, err := poolSystemd(ctx, systemctl, "show", "--all", "--property=LoadState", "--property=ActiveState", "--property=ControlGroup", unit)
	status, exact := parsePoolUnitStatus(out)
	if !exact || (err != nil && status.load != "not-found") ||
		(status.cgroup != "" && status.cgroup != "/"+poolSlice+"/"+unit) {
		return poolUnitStatus{}, errors.New("systemd cannot verify the isolated unit")
	}
	return status, nil
}

func parsePoolUnitStatus(output string) (poolUnitStatus, bool) {
	fields := make(map[string]string)
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if !ok || (key != "LoadState" && key != "ActiveState" && key != "ControlGroup") {
			return poolUnitStatus{}, false
		}
		if _, exists := fields[key]; exists {
			return poolUnitStatus{}, false
		}
		fields[key] = value
	}
	if len(fields) != 3 || (fields["LoadState"] != "loaded" && fields["LoadState"] != "not-found") || fields["ActiveState"] == "" {
		return poolUnitStatus{}, false
	}
	return poolUnitStatus{fields["LoadState"], fields["ActiveState"], fields["ControlGroup"]}, true
}

func (h linuxPoolHost) Running(ctx context.Context, lease PoolLease) (bool, error) {
	status, err := inspectPoolUnit(ctx, lease)
	if err != nil {
		return false, err
	}
	if status.load != "loaded" || status.active != "active" || status.cgroup == "" {
		return false, nil
	}
	group := filepath.Join("/sys/fs/cgroup", poolSlice, poolUnit(lease.ID))
	if err := verifyPoolCgroup(group, lease); err != nil {
		return false, err
	}
	return true, nil
}

func verifyPoolCgroup(group string, lease PoolLease) error {
	limits := []struct {
		file string
		max  int64
	}{
		{"memory.max", int64(lease.Request.MemoryMiB+vmOverheadMiB) << 20},
		{"memory.swap.max", 0},
		{"pids.max", 128},
	}
	for _, limit := range limits {
		raw, err := readPoolFile(filepath.Join(group, limit.file), 256)
		n, parseErr := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
		if err != nil || parseErr != nil || n < 0 || n > limit.max {
			return fmt.Errorf("isolated control group cannot verify %s", limit.file)
		}
	}
	raw, err := readPoolFile(filepath.Join(group, "cpu.max"), 256)
	if err != nil || !hasPoolCPUQuota(raw, lease.Request.VCPUs) {
		return errors.New("isolated control group cannot verify cpu.max")
	}
	return nil
}

func hasPoolCPUQuota(raw []byte, vcpus int) bool {
	fields := strings.Fields(string(raw))
	if len(fields) != 2 {
		return false
	}
	quota, firstErr := strconv.ParseInt(fields[0], 10, 64)
	period, secondErr := strconv.ParseInt(fields[1], 10, 64)
	return firstErr == nil && secondErr == nil && quota > 0 && period > 0 && period <= 1000000 && quota <= period*int64(vcpus)
}

func (h linuxPoolHost) Destroy(ctx context.Context, lease PoolLease) error {
	return destroyPoolStage(h.stage(lease), func() error {
		return stopPoolUnit(ctx, lease)
	})
}

func (h linuxPoolHost) CaptureCaseResult(ctx context.Context, lease PoolLease) (string, string, error) {
	stage := h.stage(lease)
	if err := disarmPoolStage(stage); err != nil {
		return "", "", err
	}
	if err := stopPoolUnit(ctx, lease); err != nil {
		return "", "", err
	}
	fd, err := unix.Open(filepath.Join(stage, caseResultName), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, os.ErrNotExist) {
		return caseResultMissing, "", nil
	}
	if err != nil {
		return caseResultInvalid, "", nil
	}
	file := os.NewFile(uintptr(fd), caseResultName)
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != caseDriveSize ||
		info.Mode().Perm() != 0660 || info.Sys().(*syscall.Stat_t).Uid != 0 ||
		info.Sys().(*syscall.Stat_t).Gid != uint32(h.cfg.RunGID) {
		return caseResultInvalid, "", nil
	}
	var raw [caseDriveSize]byte
	if _, err := io.ReadFull(file, raw[:]); err != nil {
		return caseResultInvalid, "", nil
	}
	status, digest := verifyCaseResult(raw[:], lease)
	return status, digest, nil
}

func stopPoolUnit(ctx context.Context, lease PoolLease) error {
	status, err := inspectPoolUnit(ctx, lease)
	if err != nil {
		return err
	}
	if status.active != "inactive" && status.active != "failed" {
		_, _ = poolSystemd(ctx, systemctl, "stop", poolUnit(lease.ID))
		status, err = inspectPoolUnit(ctx, lease)
		if err != nil {
			return err
		}
	}
	if status.active != "inactive" && status.active != "failed" {
		return errors.New("isolated unit has not stopped")
	}
	var fs unix.Statfs_t
	if err := unix.Statfs("/sys/fs/cgroup", &fs); err != nil || fs.Type != unix.CGROUP2_SUPER_MAGIC {
		return errors.New("the cgroup v2 mount cannot be verified during destruction")
	}
	control := filepath.Join("/sys/fs/cgroup", poolSlice, poolUnit(lease.ID), "cgroup.events")
	events, err := readPoolFile(control, 4096)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil && !hasEmptyPoolCgroup(events) {
		return errors.New("isolated control group is not empty")
	}
	return nil
}

func destroyPoolStage(stage string, proveStopped func() error) error {
	if err := disarmPoolStage(stage); err != nil {
		return err
	}
	if err := proveStopped(); err != nil {
		return err
	}
	if err := os.RemoveAll(stage); err != nil {
		return err
	}
	if _, err := os.Lstat(stage); !errors.Is(err, os.ErrNotExist) {
		return errors.New("isolated stage remains on disk")
	}
	return syncPoolDir(filepath.Dir(stage))
}

func disarmPoolStage(stage string) error {
	// A timed-out systemd client may have queued a start before it was killed.
	// Disarm the private executable before checking the unit and cgroup so a
	// start that registers after those checks cannot execute the approved VMM.
	if err := os.Remove(filepath.Join(stage, "firecracker")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func hasEmptyPoolCgroup(events []byte) bool {
	for _, line := range strings.Split(string(events), "\n") {
		if line == "populated 0" {
			return true
		}
	}
	return false
}

func poolSystemd(ctx context.Context, binary string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C"}
	out, err := cmd.Output()
	if err != nil {
		return string(out), fmt.Errorf("systemd %s failed: %w", filepath.Base(binary), err)
	}
	return string(out), nil
}
