package app

import (
	"crypto/sha256"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type sampleFile struct {
	Hash     [32]byte
	Size     int64
	Modified time.Time
}

func storageFiles(t *testing.T, root string) map[string]sampleFile {
	t.Helper()
	all := map[string]sampleFile{}
	if err := filepath.WalkDir(root, func(name string, item fs.DirEntry, err error) error {
		if err != nil || item.IsDir() {
			return err
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		info, err := item.Info()
		if err != nil {
			return err
		}
		all[name] = sampleFile{sha256.Sum256(raw), info.Size(), info.ModTime()}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return all
}
