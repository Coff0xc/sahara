package hivm

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

// PoolLedgerReview reports the recorded commitments of a privately retained
// ledger. It establishes consistency of the supplied artifacts, not the state
// of a currently running host or the authenticity of its measurements.
type PoolLedgerReview struct {
	Version            int        `json:"version"`
	ConfigSHA256       string     `json:"config_sha256"`
	LedgerSHA256       string     `json:"ledger_sha256"`
	RecordedStatus     PoolReport `json:"recorded_status"`
	TargetHostVerified bool       `json:"target_host_verified"`
}

func readReviewedPoolState(ledger io.Reader, cfg PoolConfig, configID, ledgerID string) (poolState, error) {
	var state poolState
	if ledger == nil || !validSHA256(ledgerID) {
		return state, errors.New("independent ledger digest is required")
	}
	raw, err := readPoolDocument(ledger, maxPoolLedgerBytes)
	if err != nil {
		return state, err
	}
	if evidenceDigest(raw) != ledgerID {
		return state, errors.New("independently retained ledger digest mismatch")
	}
	if err := decodePoolJSON(raw, &state); err != nil {
		return state, errors.New("reviewed pool ledger is malformed")
	}
	return state, validatePoolState(state, cfg, configID)
}

// ReviewPoolLedgerFiles only reads private local copies of the configuration
// and ledger. The independently retained digest must identify the exact
// reviewed ledger, which in turn pins the validated configuration.
func ReviewPoolLedgerFiles(configPath, ledgerPath, ledgerID string) (PoolLedgerReview, error) {
	if !validSHA256(ledgerID) {
		return PoolLedgerReview{}, errors.New("independent ledger digest is required")
	}
	config, err := openPrivatePoolReviewFile(configPath)
	if err != nil {
		return PoolLedgerReview{}, err
	}
	defer config.Close()
	data, err := readPoolDocument(config, 64<<10)
	if err != nil {
		return PoolLedgerReview{}, err
	}
	cfg, err := decodePoolConfig(data)
	if err != nil {
		return PoolLedgerReview{}, err
	}
	configID, err := poolConfigID(cfg)
	if err != nil {
		return PoolLedgerReview{}, err
	}
	ledger, err := openPrivatePoolReviewFile(ledgerPath)
	if err != nil {
		return PoolLedgerReview{}, err
	}
	defer ledger.Close()
	state, err := readReviewedPoolState(ledger, cfg, configID, ledgerID)
	if err != nil {
		return PoolLedgerReview{}, err
	}
	return PoolLedgerReview{Version: 1, ConfigSHA256: configID, LedgerSHA256: ledgerID,
		RecordedStatus: (&poolManager{cfg: cfg, state: state}).report()}, nil
}

func openPrivatePoolReviewFile(name string) (*os.File, error) {
	if strings.TrimSpace(name) == "" {
		return nil, errors.New("private local review file path is required")
	}
	path, err := filepath.Abs(name)
	if err != nil {
		return nil, err
	}
	if runtime.GOOS == "windows" && strings.HasPrefix(filepath.VolumeName(path), `\\`) {
		return nil, errors.New("review requires a local path rather than a network share")
	}
	if err := privatefile.CheckDirectory(filepath.Dir(path)); err != nil {
		return nil, err
	}
	info, err := privatefile.StatRegular(path)
	if err != nil {
		return nil, err
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	actual, err := file.Stat()
	if err != nil || !os.SameFile(info, actual) {
		file.Close()
		return nil, errors.New("private review file changed while opening")
	}
	return file, nil
}
