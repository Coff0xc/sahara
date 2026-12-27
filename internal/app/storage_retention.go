package app

import (
	"context"
	"github.com/Coff0xc/sahara/internal/storage"
	"io"
	"os"
)

func retentionDigest(ctx context.Context, path string) (string, error) {
	f, err := storage.OpenPrivate(path)
	if err != nil {
		return "", errSnapshotPath
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil {
		return "", errSnapshotPath
	}
	digest, err := copySiteBytes(ctx, io.Discard, f, before.Size())
	if err != nil {
		return "", err
	}
	after, err := os.Lstat(path)
	if err != nil || !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return "", errSnapshotChanged
	}
	return digest, nil
}
