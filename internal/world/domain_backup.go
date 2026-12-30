package world

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

const maxDomainBackupBytes = 1 << 30

// DomainBackupReceipt identifies the exact standalone snapshot and the
// independently reconstructed domain state. Tokens and credential hashes
// are not part of the receipt. The SQLite artifact itself must stay private.
type DomainBackupReceipt struct {
	Version        int                `json:"version"`
	Operation      string             `json:"operation"`
	Domain         string             `json:"domain"`
	ArtifactSHA256 string             `json:"artifact_sha256"`
	ArtifactBytes  int64              `json:"artifact_bytes"`
	Verification   LedgerVerification `json:"verification"`
}

func BackupPurchaseWorld(ctx context.Context, stateDir, artifact string, cred LedgerCredential) (DomainBackupReceipt, error) {
	return backupDomain(ctx, stateDir, artifact, cred, "purchase", purchaseDomain)
}

func RestorePurchaseWorld(ctx context.Context, stateDir, artifact, expectedSHA256 string, cred LedgerCredential) (DomainBackupReceipt, error) {
	return restoreDomain(ctx, stateDir, artifact, expectedSHA256, cred, "purchase", purchaseDomain)
}

func BackupMaintenanceWorld(ctx context.Context, stateDir, artifact string, cred LedgerCredential) (DomainBackupReceipt, error) {
	return backupDomain(ctx, stateDir, artifact, cred, "maintenance", maintenanceDomain)
}

func RestoreMaintenanceWorld(ctx context.Context, stateDir, artifact, expectedSHA256 string, cred LedgerCredential) (DomainBackupReceipt, error) {
	return restoreDomain(ctx, stateDir, artifact, expectedSHA256, cred, "maintenance", maintenanceDomain)
}

func BackupBookingWorld(ctx context.Context, stateDir, artifact string, cred LedgerCredential) (DomainBackupReceipt, error) {
	return backupDomain(ctx, stateDir, artifact, cred, "booking", bookingDomain)
}

func RestoreBookingWorld(ctx context.Context, stateDir, artifact, expectedSHA256 string, cred LedgerCredential) (DomainBackupReceipt, error) {
	return restoreDomain(ctx, stateDir, artifact, expectedSHA256, cred, "booking", bookingDomain)
}

func BackupTrainingWorld(ctx context.Context, stateDir, artifact string, cred LedgerCredential) (DomainBackupReceipt, error) {
	return backupDomain(ctx, stateDir, artifact, cred, "training", trainingDomain)
}

func RestoreTrainingWorld(ctx context.Context, stateDir, artifact, expectedSHA256 string, cred LedgerCredential) (DomainBackupReceipt, error) {
	return restoreDomain(ctx, stateDir, artifact, expectedSHA256, cred, "training", trainingDomain)
}

func BackupPrintWorld(ctx context.Context, stateDir, artifact string, cred LedgerCredential) (DomainBackupReceipt, error) {
	return backupDomain(ctx, stateDir, artifact, cred, "print", printDomain)
}

func RestorePrintWorld(ctx context.Context, stateDir, artifact, expectedSHA256 string, cred LedgerCredential) (DomainBackupReceipt, error) {
	return restoreDomain(ctx, stateDir, artifact, expectedSHA256, cred, "print", printDomain)
}

func domainBackupPath(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("%w: backup path required", ErrLedgerRule)
	}
	abs, err := filepath.Abs(path)
	if err != nil || filepath.Dir(abs) == abs {
		return "", fmt.Errorf("%w: invalid backup path", ErrLedgerRule)
	}
	return abs, nil
}

// A snapshot is exactly one file. An orphan journal, shared memory or WAL
// is never attached to an artifact or a previously unoccupied destination.
func noDomainBackupFiles(path string, includeMain bool) error {
	suffixes := []string{"-journal", "-wal", "-shm"}
	if includeMain {
		suffixes = append(suffixes, "")
	}
	for _, suffix := range suffixes {
		if _, err := os.Lstat(path + suffix); err == nil {
			return fmt.Errorf("%w: backup path already occupied or has companion files", ErrLedgerConflict)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (ledger *domainLedger[S, T, C, E]) authorizeBackup(ctx context.Context, cred LedgerCredential) error {
	tx, _, actor, err := ledger.begin(ctx, cred)
	if err != nil {
		return err
	}
	if actor.Role != LedgerAdmin {
		return errors.Join(ErrLedgerPermission, tx.Rollback())
	}
	return tx.Rollback()
}

func backupDomain[S any, T domainState, C domainCommand, E domainEvent[C]](ctx context.Context, stateDir, artifact string, cred LedgerCredential, name string, domain domainLedgerSpec[S, T, C, E]) (result DomainBackupReceipt, returnErr error) {
	sourceDir, err := domainBackupPath(stateDir)
	if err != nil {
		return result, err
	}
	destination, err := domainBackupPath(artifact)
	if err != nil {
		return result, err
	}
	parent := filepath.Dir(destination)
	if err := privatefile.CheckDirectory(parent); err != nil {
		return result, err
	}
	if err := privatefile.CheckDirectory(sourceDir); err != nil {
		return result, err
	}
	// A differently named private backup may share a directory, but never
	// acquire the name of a domain's live database or a SQLite sidecar.
	sourceInfo, err := os.Stat(sourceDir)
	if err != nil {
		return result, err
	}
	parentInfo, err := os.Stat(parent)
	if err != nil {
		return result, err
	}
	databases := []string{ledgerDatabase, maintenanceDatabase, bookingDatabase, trainingDatabase, printDatabase, shipmentDatabase, domain.filename}
	reserved := false
	for _, database := range databases {
		for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
			reserved = reserved || strings.EqualFold(filepath.Base(destination), database+suffix)
		}
	}
	if reserved {
		if os.SameFile(sourceInfo, parentInfo) {
			return result, ErrLedgerConflict
		}
		// A separate live domain directory must not acquire an unrelated
		// database or a presently absent companion from this backup either.
		for _, database := range databases {
			if _, err := os.Lstat(filepath.Join(parent, database)); err == nil {
				return result, ErrLedgerConflict
			} else if !errors.Is(err, os.ErrNotExist) {
				return result, err
			}
		}
	}
	if err := noDomainBackupFiles(destination, true); err != nil {
		return result, err
	}
	ledger, err := openDomainLedger(ctx, sourceDir, domain)
	if err != nil {
		return result, err
	}
	defer func() { returnErr = errors.Join(returnErr, ledger.Close()) }()
	if err := ledger.authorizeBackup(ctx, cred); err != nil {
		return result, err
	}
	stageDir, err := privatefile.MkdirTemp(parent, ".domain-backup-")
	if err != nil {
		return result, err
	}
	defer func() { returnErr = errors.Join(returnErr, os.RemoveAll(stageDir)) }()
	staged := filepath.Join(stageDir, domain.filename)
	file, err := privatefile.CreateExclusive(staged)
	if err != nil {
		return result, err
	}
	if err := file.Close(); err != nil {
		return result, err
	}
	// VACUUM INTO takes one consistent SQLite image, even if an independent
	// connection commits another revision meanwhile. Authorize and rebuild
	// that exact staged image again before it can become an external file.
	if _, err := ledger.db.ExecContext(ctx, "VACUUM INTO ?", filepath.ToSlash(staged)); err != nil {
		return result, err
	}
	// SQLite may replace the file on some platforms. Its permissions are
	// checked below before any publication.
	digest, size, err := readDomainBackup(ctx, staged, io.Discard)
	if err != nil {
		return result, err
	}
	verification, err := verifyDomainBackup(ctx, stageDir, cred, domain)
	if err != nil {
		return result, err
	}
	after, afterSize, err := readDomainBackup(ctx, staged, io.Discard)
	if err != nil {
		return result, err
	}
	if after != digest || afterSize != size {
		return result, fmt.Errorf("%w: validated backup bytes changed", ErrLedgerIntegrity)
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if err := noDomainBackupFiles(destination, true); err != nil {
		return result, err
	}
	if err := publishDomainBackup(staged, destination); err != nil {
		return result, err
	}
	return DomainBackupReceipt{Version: 1, Operation: "backup", Domain: name, ArtifactSHA256: digest, ArtifactBytes: size, Verification: verification}, nil
}

func restoreDomain[S any, T domainState, C domainCommand, E domainEvent[C]](ctx context.Context, stateDir, artifact, expectedSHA256 string, cred LedgerCredential, name string, domain domainLedgerSpec[S, T, C, E]) (result DomainBackupReceipt, returnErr error) {
	decoded, err := hex.DecodeString(expectedSHA256)
	if err != nil || len(decoded) != sha256.Size || hex.EncodeToString(decoded) != expectedSHA256 {
		return result, fmt.Errorf("%w: independent lowercase SHA-256 required", ErrLedgerRule)
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	destination, err := domainBackupPath(stateDir)
	if err != nil {
		return result, err
	}
	source, err := domainBackupPath(artifact)
	if err != nil {
		return result, err
	}
	parent := filepath.Dir(destination)
	if err := privatefile.CheckDirectory(parent); err != nil {
		return result, err
	}
	if err := privatefile.CheckDirectory(filepath.Dir(source)); err != nil {
		return result, err
	}
	if _, err := os.Lstat(destination); err == nil {
		return result, ErrLedgerConflict
	} else if !errors.Is(err, os.ErrNotExist) {
		return result, err
	}
	stageDir, err := privatefile.MkdirTemp(parent, ".domain-restore-")
	if err != nil {
		return result, err
	}
	defer func() { returnErr = errors.Join(returnErr, os.RemoveAll(stageDir)) }()
	staged := filepath.Join(stageDir, domain.filename)
	file, err := privatefile.CreateExclusive(staged)
	if err != nil {
		return result, err
	}
	// Never open the source as a SQLite database. Only the copied bytes that
	// match the independent pin can be interpreted as domain state.
	digest, size, copyErr := readDomainBackup(ctx, source, file)
	if err := errors.Join(copyErr, file.Sync(), file.Close()); err != nil {
		return result, err
	}
	if digest != expectedSHA256 {
		return result, fmt.Errorf("%w: backup SHA-256 differs from independent pin", ErrLedgerIntegrity)
	}
	verification, err := verifyDomainBackup(ctx, stageDir, cred, domain)
	if err != nil {
		return result, err
	}
	after, afterSize, err := readDomainBackup(ctx, staged, io.Discard)
	if err != nil {
		return result, err
	}
	if after != digest || afterSize != size {
		return result, fmt.Errorf("%w: validated backup bytes changed", ErrLedgerIntegrity)
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	// The restored directory must itself be new. Two concurrent restores
	// cannot merge their state or replace an existing world.
	if err := privatefile.Mkdir(destination); err != nil {
		if errors.Is(err, os.ErrExist) {
			return result, ErrLedgerConflict
		}
		return result, err
	}
	published := false
	defer func() {
		if !published {
			// Only remove the directory if it remains empty. Do not delete
			// arbitrary contents added by an independent local process.
			if err := os.Remove(destination); err != nil && !errors.Is(err, os.ErrNotExist) {
				returnErr = errors.Join(returnErr, err)
			}
		}
	}()
	target := filepath.Join(destination, domain.filename)
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if err := privatefile.CheckDirectory(destination); err != nil {
		return result, err
	}
	if err := noDomainBackupFiles(target, true); err != nil {
		return result, err
	}
	if err := publishDomainBackup(staged, target); err != nil {
		return result, err
	}
	if err := syncDomainBackupDirectory(parent); err != nil {
		return result, errors.Join(err, retractDomainBackup(staged, target))
	}
	published = true
	return DomainBackupReceipt{Version: 1, Operation: "restore", Domain: name, ArtifactSHA256: digest, ArtifactBytes: size, Verification: verification}, nil
}

func verifyDomainBackup[S any, T domainState, C domainCommand, E domainEvent[C]](ctx context.Context, stageDir string, cred LedgerCredential, domain domainLedgerSpec[S, T, C, E]) (LedgerVerification, error) {
	var result LedgerVerification
	path := filepath.Join(stageDir, domain.filename)
	if err := noDomainBackupFiles(path, false); err != nil {
		return result, err
	}
	info, err := privatefile.StatRegular(path)
	if err != nil || info.Size() <= 0 || info.Size() > maxDomainBackupBytes {
		return result, fmt.Errorf("%w: invalid bounded private SQLite backup", ErrLedgerIntegrity)
	}
	ledger, err := openDomainLedger(ctx, stageDir, domain)
	if err != nil {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		return result, errors.Join(ErrLedgerIntegrity, err)
	}
	result, err = func() (LedgerVerification, error) {
		if err := ledger.authorizeBackup(ctx, cred); err != nil {
			return LedgerVerification{}, err
		}
		var integrity string
		if err := ledger.db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
			if ctx.Err() != nil {
				return LedgerVerification{}, ctx.Err()
			}
			return LedgerVerification{}, fmt.Errorf("%w: SQLite integrity check failed", ErrLedgerIntegrity)
		}
		return ledger.Verify(ctx, cred)
	}()
	if err := errors.Join(err, ledger.Close()); err != nil {
		return LedgerVerification{}, err
	}
	if err := noDomainBackupFiles(path, false); err != nil {
		return LedgerVerification{}, err
	}
	return result, nil
}

// readDomainBackup checks the input identity and copies and hashes the same
// bytes in bounded, cancelable chunks. io.Discard just recomputes the digest.
func readDomainBackup(ctx context.Context, path string, output io.Writer) (string, int64, error) {
	if err := noDomainBackupFiles(path, false); err != nil {
		return "", 0, err
	}
	info, err := privatefile.StatRegular(path)
	if err != nil || info.Size() <= 0 || info.Size() > maxDomainBackupBytes {
		return "", 0, fmt.Errorf("%w: invalid bounded private SQLite backup", ErrLedgerIntegrity)
	}
	file, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) || opened.Size() != info.Size() || !opened.ModTime().Equal(info.ModTime()) {
		return "", 0, fmt.Errorf("%w: backup identity changed", ErrLedgerIntegrity)
	}
	h := sha256.New()
	buffer := make([]byte, 64<<10)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return "", 0, err
		}
		n, readErr := file.Read(buffer)
		if total += int64(n); total > maxDomainBackupBytes || total > info.Size() {
			return "", 0, fmt.Errorf("%w: backup grew during verification", ErrLedgerIntegrity)
		}
		if n > 0 {
			written, err := output.Write(buffer[:n])
			if err != nil {
				return "", 0, err
			}
			if written != n {
				return "", 0, io.ErrShortWrite
			}
			_, _ = h.Write(buffer[:n])
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return "", 0, readErr
		}
	}
	final, err := privatefile.StatRegular(path)
	if err != nil || !os.SameFile(info, final) || total != info.Size() || final.Size() != total || !final.ModTime().Equal(info.ModTime()) {
		return "", 0, fmt.Errorf("%w: backup identity changed", ErrLedgerIntegrity)
	}
	if err := noDomainBackupFiles(path, false); err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), total, nil
}

func publishDomainBackup(staged, destination string) error {
	if err := privatefile.Publish(staged, destination); err != nil {
		if errors.Is(err, os.ErrExist) {
			return errors.Join(ErrLedgerConflict, err)
		}
		// Publish may report a directory-sync error after linking. Retract
		// only a name proven to be ours; leave any competing file intact.
		return errors.Join(err, retractDomainBackup(staged, destination))
	}
	return nil
}

func retractDomainBackup(staged, destination string) error {
	stagedInfo, err := privatefile.StatRegular(staged)
	if err != nil {
		return err
	}
	if current, err := os.Lstat(destination); err == nil && os.SameFile(stagedInfo, current) {
		return os.Remove(destination)
	}
	return nil
}

func syncDomainBackupDirectory(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(directory.Sync(), directory.Close())
}
