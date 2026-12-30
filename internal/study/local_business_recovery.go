package study

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/world"
)

// BusinessRecoveryEvidence binds the actual standalone SQLite artifact to the
// independently asserted position at the time of the backup. The artifact and
// all synthetic credentials remain in the private run directory.
type BusinessRecoveryEvidence struct {
	Backup                 world.DomainBackupReceipt `json:"backup"`
	Restore                world.DomainBackupReceipt `json:"restore"`
	IndependentArtifactSHA string                    `json:"independent_artifact_sha256"`
	WrongDigestRejected    bool                      `json:"wrong_digest_rejected"`
	ExistingStateRejected  bool                      `json:"existing_state_rejected"`
	RestoredStateVerified  bool                      `json:"restored_state_verified"`
	OriginalStatePreserved bool                      `json:"original_state_preserved"`
}

type businessRecoveryPoint[S, E any] struct {
	Evidence     BusinessRecoveryEvidence
	original     string
	state        S
	events       []E
	verification world.LedgerVerification
}

func verifyPrivateBusinessFile(path string, maximum int64) (string, int64, error) {
	info, err := privatefile.StatRegular(path)
	if err != nil || info.Size() < 1 || info.Size() > maximum {
		return "", 0, errors.New("expected a bounded private artifact")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", 0, errors.New("open private backup artifact")
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return "", 0, errors.New("private backup artifact changed during open")
	}
	hash := sha256.New()
	size, err := io.Copy(hash, io.LimitReader(file, maximum+1))
	if err != nil || size != info.Size() || size > maximum {
		return "", 0, errors.New("private backup artifact changed during verification")
	}
	return hex.EncodeToString(hash.Sum(nil)), size, nil
}

// recoverLocalBusiness takes the real snapshot while the service is running,
// verifies a fresh restore against an independently calculated artifact hash,
// and retains the original world for a later read-only noninterference check.
func recoverLocalBusiness[S, E any](live *localBusinessRun, resourceID, domain string, state S, events []E, expected world.LedgerVerification) (*businessRecoveryPoint[S, E], error) {
	point := &businessRecoveryPoint[S, E]{original: live.directory, state: state, events: slices.Clone(events), verification: expected}
	artifact := filepath.Join(live.root, "snapshot.sqlite")
	credential := filepath.Join(live.root, "actor-administrator.json")
	if err := live.invoke(&point.Evidence.Backup, "world", "resource", "backup", "--id", resourceID, "--state-dir", live.directory, "--artifact", artifact, "--credential", credential); err != nil {
		return point, errors.New("actual local resource backup failed")
	}
	digest, size, err := verifyPrivateBusinessFile(artifact, 64<<20)
	if err != nil {
		return point, err
	}
	point.Evidence.IndependentArtifactSHA = digest
	backup := point.Evidence.Backup
	if backup != (world.DomainBackupReceipt{Version: 1, Operation: "backup", Domain: domain, ArtifactSHA256: digest, ArtifactBytes: size, Verification: expected}) {
		return point, errors.New("backup receipt differs from independent artifact and business state")
	}
	if err := live.stop(); err != nil {
		return point, err
	}
	if err := verifyOfflineBusiness(live, state, events, expected); err != nil {
		return point, err
	}
	invalid := filepath.Join(live.root, "rejected-restore")
	badDigest := strings.Repeat("0", 64)
	if badDigest == digest {
		badDigest = strings.Repeat("1", 64)
	}
	if err := live.invokeRejected("ledger integrity check failed: backup SHA-256 differs from independent pin", "world", "resource", "restore", "--id", resourceID, "--state-dir", invalid, "--artifact", artifact, "--credential", credential, "--sha256", badDigest); err != nil {
		return point, err
	}
	if _, err := os.Lstat(invalid); !errors.Is(err, os.ErrNotExist) {
		return point, errors.New("rejected digest left a restore target")
	}
	point.Evidence.WrongDigestRejected = true
	if err := live.invokeRejected(world.ErrLedgerConflict.Error(), "world", "resource", "restore", "--id", resourceID, "--state-dir", point.original, "--artifact", artifact, "--credential", credential, "--sha256", digest); err != nil {
		return point, err
	}
	if err := verifyOfflineBusiness(live, state, events, expected); err != nil {
		return point, err
	}
	point.Evidence.ExistingStateRejected = true
	restored := filepath.Join(live.root, "state-restored")
	if err := live.invoke(&point.Evidence.Restore, "world", "resource", "restore", "--id", resourceID, "--state-dir", restored, "--artifact", artifact, "--credential", credential, "--sha256", digest); err != nil {
		return point, errors.New("actual local resource restore failed")
	}
	if point.Evidence.Restore != (world.DomainBackupReceipt{Version: 1, Operation: "restore", Domain: domain, ArtifactSHA256: digest, ArtifactBytes: size, Verification: expected}) {
		return point, errors.New("restore receipt differs from independently verified snapshot")
	}
	live.directory = restored
	if err := verifyOfflineBusiness(live, state, events, expected); err != nil {
		return point, err
	}
	point.Evidence.RestoredStateVerified = true
	return point, nil
}

func verifyOriginalBusinessAfterRecovery[S, E any](live *localBusinessRun, point *businessRecoveryPoint[S, E]) error {
	if point == nil || live.server != nil || live.directory == point.original || !point.Evidence.RestoredStateVerified {
		return errors.New("local business restore and later branch state are required")
	}
	restored := live.directory
	live.directory = point.original
	defer func() { live.directory = restored }()
	if err := verifyOfflineBusiness(live, point.state, point.events, point.verification); err != nil {
		return errors.New("original business world changed after restoring a new branch")
	}
	point.Evidence.OriginalStatePreserved = true
	return nil
}
