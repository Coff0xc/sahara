package sensor

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
)

const (
	policyCacheFile     = "policy-cache.json"
	policyCacheVersion  = 1
	policyCacheMaxBytes = 16 << 10
	policyCacheMaxAge   = 5 * time.Minute
)

type policyCacheRecord struct {
	Version        int          `json:"version"`
	NodeID         string       `json:"node_id"`
	SensorID       string       `json:"sensor_id"`
	ScenarioSHA256 string       `json:"scenario_sha256"`
	SavedAt        int64        `json:"saved_at"`
	Policy         model.Policy `json:"policy"`
}

type signedPolicyCache struct {
	Record policyCacheRecord `json:"record"`
	MAC    string            `json:"mac"`
}

func scenarioDigest(bundleJSON []byte) string {
	digest := sha256.Sum256(bundleJSON)
	return hex.EncodeToString(digest[:])
}

func noScenarioDigest() string { return scenarioDigest([]byte("sahara-no-scenario-v1")) }

func checkPolicyCachePath(path string, allowMissing bool) error {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return errors.New("policy cache directory path is invalid")
	}
	volume := filepath.VolumeName(absolute)
	root := string(os.PathSeparator)
	if volume != "" {
		root = volume + string(os.PathSeparator)
	}
	relative, err := filepath.Rel(root, absolute)
	if err != nil {
		return errors.New("policy cache directory path is invalid")
	}
	current := root
	parts := strings.Split(relative, string(os.PathSeparator))
	for index, part := range parts {
		if part == "" || part == "." {
			continue
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) && allowMissing {
			continue
		}
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return errors.New("policy cache directory path is unsafe")
		}
		if index < len(parts)-1 && !info.IsDir() {
			return errors.New("policy cache directory path is unsafe")
		}
	}
	return nil
}

func policyCacheDirectory(path string, create bool) error {
	if create {
		if err := checkPolicyCachePath(path, true); err != nil {
			return err
		}
		if err := os.MkdirAll(path, 0o700); err != nil {
			return errors.New("cannot create policy cache directory")
		}
	}
	if err := checkPolicyCachePath(path, false); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("policy cache directory is unsafe")
	}
	if create {
		if err := os.Chmod(path, 0o700); err != nil {
			return errors.New("cannot restrict policy cache directory")
		}
	}
	return nil
}

func (value *Runtime) cacheRecord(policy model.Policy, savedAt time.Time) (policyCacheRecord, error) {
	if value.Config.NodeID == "" || value.Config.SensorID == "" || value.scenarioSHA256 == "" || !validPolicy(policy) {
		return policyCacheRecord{}, errors.New("policy cache identity or policy is invalid")
	}
	return policyCacheRecord{Version: policyCacheVersion, NodeID: value.Config.NodeID,
		SensorID: value.Config.SensorID, ScenarioSHA256: value.scenarioSHA256,
		SavedAt: savedAt.Unix(), Policy: policy}, nil
}

func policyCacheMAC(key string, record policyCacheRecord) (string, error) {
	if len(strings.TrimSpace(key)) < 32 {
		return "", errors.New("policy cache integrity key is unavailable")
	}
	body, err := json.Marshal(record)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, []byte(key))
	_, _ = mac.Write([]byte("sahara-node-policy-cache-v1\x00"))
	_, _ = mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func (value *Runtime) persistPolicyCache(policy model.Policy, savedAt time.Time) error {
	record, err := value.cacheRecord(policy, savedAt)
	if err != nil {
		return err
	}
	mac, err := policyCacheMAC(value.Config.EvidenceKey, record)
	if err != nil {
		return err
	}
	data, err := json.Marshal(signedPolicyCache{Record: record, MAC: mac})
	if err != nil || len(data) > policyCacheMaxBytes {
		return errors.New("policy cache exceeds size limit")
	}
	if err := policyCacheDirectory(value.Config.StateDir, true); err != nil {
		return err
	}
	temp, err := os.CreateTemp(value.Config.StateDir, ".policy-cache-*.tmp")
	if err != nil {
		return errors.New("cannot create policy cache staging file")
	}
	tempName := temp.Name()
	defer os.Remove(tempName)
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return errors.New("cannot restrict policy cache staging file")
	}
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return errors.New("cannot write policy cache staging file")
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return errors.New("cannot sync policy cache staging file")
	}
	if err := temp.Close(); err != nil {
		return errors.New("cannot close policy cache staging file")
	}
	if err := os.Rename(tempName, filepath.Join(value.Config.StateDir, policyCacheFile)); err != nil {
		return errors.New("cannot install policy cache")
	}
	if directory, err := os.Open(value.Config.StateDir); err == nil {
		_ = directory.Sync()
		_ = directory.Close()
	}
	return nil
}

func (value *Runtime) readPolicyCache(now time.Time) (policyCacheRecord, error) {
	if value.Config.NodeID == "" || value.Config.SensorID == "" || value.scenarioSHA256 == "" {
		return policyCacheRecord{}, errors.New("policy cache identity is unavailable")
	}
	if err := policyCacheDirectory(value.Config.StateDir, false); err != nil {
		return policyCacheRecord{}, err
	}
	path := filepath.Join(value.Config.StateDir, policyCacheFile)
	info, err := os.Lstat(path)
	if err != nil {
		return policyCacheRecord{}, errors.New("policy cache is unavailable")
	}
	if !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > policyCacheMaxBytes ||
		(runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0) {
		return policyCacheRecord{}, errors.New("policy cache file is unsafe")
	}
	file, err := os.Open(path)
	if err != nil {
		return policyCacheRecord{}, errors.New("policy cache cannot be opened")
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, policyCacheMaxBytes+1))
	if err != nil || len(data) > policyCacheMaxBytes {
		return policyCacheRecord{}, errors.New("policy cache exceeds size limit")
	}
	var signed signedPolicyCache
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&signed); err != nil {
		return policyCacheRecord{}, errors.New("policy cache encoding is invalid")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return policyCacheRecord{}, errors.New("policy cache has trailing data")
	}
	record := signed.Record
	if record.Version != policyCacheVersion || record.NodeID != value.Config.NodeID ||
		record.SensorID != value.Config.SensorID || record.ScenarioSHA256 != value.scenarioSHA256 ||
		record.SavedAt <= 0 || !validPolicy(record.Policy) {
		return policyCacheRecord{}, errors.New("policy cache identity or policy validation failed")
	}
	savedAt := time.Unix(record.SavedAt, 0)
	age := now.Sub(savedAt)
	if age < 0 || age > policyCacheMaxAge ||
		(record.Policy.ExpiresAt != nil && *record.Policy.ExpiresAt <= float64(now.Unix())) {
		return policyCacheRecord{}, errors.New("policy cache is expired")
	}
	expected, err := policyCacheMAC(value.Config.EvidenceKey, record)
	if err != nil || !hmac.Equal([]byte(expected), []byte(signed.MAC)) {
		return policyCacheRecord{}, errors.New("policy cache authentication failed")
	}
	return record, nil
}

func conservativePolicy(policy model.Policy) model.Policy {
	policy.ChallengeEnabled = false
	policy.NarrativeProfile = ""
	if policy.Mode != "paused" {
		policy.Mode = "observe"
	}
	return policy
}
