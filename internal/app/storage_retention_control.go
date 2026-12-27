package app

import (
	"context"
	"errors"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
	"os"
	"path/filepath"
)

const maxRetentionDatabase int64 = 8 << 30

var (
	errRetentionBusy     = errors.New("stop control and all database clients before retention; resolve any SQLite sidecars through normal clean shutdown")
	errRetentionScope    = errors.New("require standalone private control state with a local .env, no setup or fleet parent and no recovery pair")
	errRetentionSpace    = errors.New("insufficient or unverifiable free space for retention, private recovery rehearsal and control journal")
	errRetentionEvidence = errors.New("control integrity, evidence, audit key or recovery coverage could not be verified")
)

// Acquire this lease after any setup-site locks. Legacy environment-only
// servers remain supported. Standalone retention always requires the file
// and also rejects open SQLite sidecars, including a zero-length WAL.
func controlProfileLease(state string, exclusive bool) (func(), error) {
	path := filepath.Join(state, ".env")
	var file *os.File
	var err error
	if exclusive {
		file, err = storage.OpenPrivate(path)
	} else {
		file, err = os.Open(path)
		if errors.Is(err, os.ErrNotExist) {
			return func() {}, nil
		}
	}
	if err != nil {
		return nil, errRetentionScope
	}
	if lockSiteFile(file, exclusive) != nil {
		file.Close()
		return nil, errRetentionBusy
	}
	release := func() { unlockSiteFile(file); _ = file.Close() }
	opened, openErr := file.Stat()
	info, statErr := os.Stat(path)
	if openErr != nil || statErr != nil || !info.Mode().IsRegular() || !os.SameFile(opened, info) ||
		exclusive && (info.Size() == 0 || info.Size() > 64<<10) {
		release()
		return nil, errRetentionScope
	}
	return release, nil
}

type retentionInput struct {
	path, hash string
	info       os.FileInfo
}

func readRetentionInput(ctx context.Context, path string, limit int64) (retentionInput, error) {
	info, err := privatefile.StatRegular(path)
	if err != nil || info.Size() <= 0 || info.Size() > limit {
		return retentionInput{}, errSnapshotPath
	}
	hash, err := retentionDigest(ctx, path)
	if err != nil {
		return retentionInput{}, err
	}
	return retentionInput{path: path, hash: hash, info: info}, nil
}

func (r retentionInput) unchanged(ctx context.Context) bool {
	info, err := privatefile.StatRegular(r.path)
	if err != nil || !os.SameFile(info, r.info) || info.Size() != r.info.Size() || !info.ModTime().Equal(r.info.ModTime()) {
		return false
	}
	hash, err := retentionDigest(ctx, r.path)
	return err == nil && hash == r.hash
}

func standaloneQuiet(path string) bool {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			return false
		}
	}
	return true
}
