package hivm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"regexp"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
)

var (
	poolID        = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)
	leaseID       = regexp.MustCompile(`^[a-f0-9]{32}$`)
	poolPath      = regexp.MustCompile(`^/[a-zA-Z0-9_./-]+$`)
	bootIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

const (
	poolFormat = 1
	maxRecords = 10000
)

type PoolArtifact struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

type PoolConfig struct {
	Version         int           `json:"version"`
	Site            string        `json:"site"`
	StateDir        string        `json:"state_dir"`
	RunUID          int           `json:"run_uid"`
	RunGID          int           `json:"run_gid"`
	Firecracker     PoolArtifact  `json:"firecracker"`
	Kernel          PoolArtifact  `json:"kernel"`
	RootFS          PoolArtifact  `json:"rootfs"`
	Initrd          *PoolArtifact `json:"initrd,omitempty"`
	MaxLeaseSeconds int           `json:"max_lease_seconds"`
	MaxIdleSeconds  int           `json:"max_idle_seconds"`
	MaxInstances    int           `json:"max_instances"`
	MaxVCPUs        int           `json:"max_vcpus"`
	MaxMemoryMiB    int           `json:"max_memory_mib"`
	MaxCPUSeconds   int           `json:"max_reserved_cpu_seconds"`
	MaxAssetBytes   int64         `json:"max_asset_bytes"`
}

type PoolRequest struct {
	Task         string    `json:"task"`
	BeforeSHA256 string    `json:"before_sha256"`
	VCPUs        int       `json:"vcpus"`
	MemoryMiB    int       `json:"memory_mib"`
	Seconds      int       `json:"seconds"`
	CaseReplay   bool      `json:"case_replay,omitempty"`
	ReplayWorld  CaseWorld `json:"replay_world,omitzero"`
}

type PoolEvent struct {
	State  string    `json:"state"`
	Reason string    `json:"reason"`
	At     time.Time `json:"at"`
}

type PoolLease struct {
	ID          string      `json:"id"`
	Request     PoolRequest `json:"request"`
	AfterSHA256 string      `json:"after_sha256,omitempty"`
	CaseResult  string      `json:"case_result,omitempty"`
	ImageSHA256 string      `json:"image_sha256"`
	Expires     time.Time   `json:"expires"`
	Seconds     int         `json:"effective_seconds"`
	AssetBytes  int64       `json:"reserved_asset_bytes"`
	BootID      string      `json:"boot_id"`
	State       string      `json:"state"`
	Events      []PoolEvent `json:"events"`
}

func (lease PoolLease) validCaseResult() bool {
	if !lease.Request.replayEnabled() {
		return lease.CaseResult == ""
	}
	switch lease.CaseResult {
	case "":
		return lease.State != "destroyed" && lease.AfterSHA256 == ""
	case caseResultMissing, caseResultInvalid:
		return lease.AfterSHA256 == "" && lease.State != "preparing" && lease.State != "running"
	case caseResultMatched:
		return validSHA256(lease.AfterSHA256) && lease.State != "preparing" && lease.State != "running"
	default:
		return false
	}
}

type PoolReport struct {
	Site        string            `json:"site"`
	Enabled     bool              `json:"enabled"`
	Quarantined bool              `json:"quarantined"`
	Refusals    map[string]uint64 `json:"refusals"`
	Leases      []PoolLease       `json:"leases"`
	Reserved    PoolResources     `json:"reserved"`
	Limits      PoolResources     `json:"limits"`
}

// PoolResources counts reserved capacity, not observed runtime consumption.
// Memory includes the per-lease VMM allowance, while CPU seconds reserve the
// full effective lease lifetime until independently verified destruction.
type PoolResources struct {
	Instances  int   `json:"instances"`
	VCPUs      int   `json:"vcpus"`
	MemoryMiB  int   `json:"memory_mib"`
	CPUSeconds int   `json:"cpu_seconds"`
	AssetBytes int64 `json:"asset_bytes"`
}

type PoolDecision struct {
	Tier   string     `json:"tier"`
	Reason string     `json:"reason"`
	Lease  *PoolLease `json:"lease,omitempty"`
}

type poolHost interface {
	Ready(context.Context) (int64, error)
	BootID() (string, error)
	Launch(context.Context, PoolLease) error
	Running(context.Context, PoolLease) (bool, error)
	Destroy(context.Context, PoolLease) error
	CaptureCaseResult(context.Context, PoolLease) (string, string, error)
}

func LoadPoolConfig(path string) (PoolConfig, error) {
	if err := verifyPoolConfigPath(path); err != nil {
		return PoolConfig{}, err
	}
	return LoadPoolConfigForReview(path)
}

// LoadPoolConfigForReview reads an archived configuration for offline
// verification. It does not establish the host ownership required by pool
// operations; LoadPoolConfig remains their administrative entry point.
func LoadPoolConfigForReview(path string) (PoolConfig, error) {
	data, err := readPoolFile(path, 64<<10)
	if err != nil {
		return PoolConfig{}, err
	}
	return decodePoolConfig(data)
}

func decodePoolConfig(data []byte) (PoolConfig, error) {
	var cfg PoolConfig
	if err := decodePoolJSON(data, &cfg); err != nil {
		return cfg, errors.New("invalid pool configuration JSON")
	}
	return cfg, cfg.validate()
}

func decodePoolJSON(data []byte, dst any) error {
	if err := canonical.ValidateUniqueJSONKeys(data); err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return decoder.Decode(dst)
}

func readPoolFile(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readPoolDocument(f, limit)
}

func readPoolDocument(reader io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if int64(len(data)) > limit {
		return nil, errors.New("pool document exceeds its size limit")
	}
	return data, err
}

func (cfg PoolConfig) validate() error {
	if cfg.Version != poolFormat || !poolID.MatchString(cfg.Site) ||
		!validPoolPath(cfg.StateDir) || cfg.RunUID < 1 || cfg.RunUID > 2147483646 ||
		cfg.RunGID < 1 || cfg.RunGID > 2147483646 ||
		cfg.MaxLeaseSeconds < 5 || cfg.MaxLeaseSeconds > 3600 ||
		cfg.MaxIdleSeconds < 5 || cfg.MaxIdleSeconds > cfg.MaxLeaseSeconds ||
		cfg.MaxInstances < 1 || cfg.MaxInstances > 128 ||
		cfg.MaxVCPUs < 1 || cfg.MaxVCPUs > 128 ||
		cfg.MaxMemoryMiB < 128 || cfg.MaxMemoryMiB > 262144 ||
		cfg.MaxCPUSeconds < 1 || cfg.MaxCPUSeconds > 460800 ||
		cfg.MaxAssetBytes < 1 || cfg.MaxAssetBytes > 32<<30 {
		return errors.New("invalid pool configuration or resource limits")
	}
	artifacts := []PoolArtifact{cfg.Firecracker, cfg.Kernel, cfg.RootFS}
	if cfg.Initrd != nil {
		artifacts = append(artifacts, *cfg.Initrd)
	}
	for _, artifact := range artifacts {
		if !validPoolPath(artifact.Path) || !validSHA256(artifact.SHA256) {
			return errors.New("invalid approved artifact path or sha256")
		}
	}
	return nil
}

func validPoolPath(value string) bool {
	return poolPath.MatchString(value) && path.IsAbs(value) && path.Clean(value) == value
}

func validBootID(id string) bool { return bootIDPattern.MatchString(id) }

func validSHA256(value string) bool {
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == 32 && hex.EncodeToString(decoded) == value
}

func (cfg PoolConfig) validateRequest(req PoolRequest) error {
	if !poolID.MatchString(req.Task) || !validSHA256(req.BeforeSHA256) || (req.CaseReplay && !caseTask(req.Task)) ||
		(req.ReplayWorld != (CaseWorld{}) && (!req.CaseReplay || !req.ReplayWorld.valid(cfg.Site))) ||
		req.VCPUs < 1 || req.VCPUs > min(32, cfg.MaxVCPUs) ||
		req.MemoryMiB < 128 || req.MemoryMiB > min(32768, cfg.MaxMemoryMiB) ||
		req.Seconds < 5 || req.Seconds > cfg.MaxLeaseSeconds {
		return errors.New("invalid pool request")
	}
	return nil
}

func poolConfigID(cfg PoolConfig) (string, error) {
	raw, err := json.Marshal(cfg)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:]), nil
}

type PoolCommand struct {
	Name        string
	Request     PoolRequest
	LeaseID     string
	AfterSHA256 string
}

type PoolCheck struct {
	Site               string `json:"site"`
	PrerequisitesReady bool   `json:"prerequisites_ready"`
	AssetBytes         int64  `json:"asset_bytes"`
}
