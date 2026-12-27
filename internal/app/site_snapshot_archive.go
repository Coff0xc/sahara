package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	maxSnapshotFiles    = 8192
	maxSnapshotManifest = 2 << 20
	snapshotWorkFactor  = 18
)

type siteManifest struct {
	Format  string      `json:"format"`
	Schema  int         `json:"control_schema"`
	Created time.Time   `json:"created_at"`
	Files   []siteEntry `json:"files"`
	source  map[string]os.FileInfo
}

type siteEntry struct {
	Name string `json:"path"`
	Size int64  `json:"bytes"`
	Hash string `json:"sha256"`
}

func (m siteManifest) equal(other siteManifest) bool {
	return m.Format == other.Format && m.Schema == other.Schema && slices.Equal(m.Files, other.Files)
}

func (m siteManifest) unchanged(after siteManifest) bool {
	if !m.equal(after) {
		return false
	}
	for name, old := range m.source {
		now, ok := after.source[name]
		if !ok || !os.SameFile(old, now) || !old.ModTime().Equal(now.ModTime()) {
			return false
		}
	}
	return true
}

var snapshotComponent = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)

func safeSnapshotName(name string) bool {
	if len(name) > 240 || !filepath.IsLocal(filepath.FromSlash(name)) {
		return false
	}
	parts := strings.Split(name, "/")
	if len(parts) > 8 {
		return false
	}
	for _, part := range parts {
		if !snapshotComponent.MatchString(part) || strings.HasSuffix(part, ".") {
			return false
		}
		switch strings.ToLower(strings.SplitN(part, ".", 2)[0]) {
		case "con", "aux", "prn", "nul", "com1", "com2", "com3", "com4", "com5", "com6", "com7", "com8", "com9", "lpt1", "lpt2", "lpt3", "lpt4", "lpt5", "lpt6", "lpt7", "lpt8", "lpt9":
			return false
		}
	}
	return true
}

func copySiteBytes(ctx context.Context, dst io.Writer, src io.Reader, n int64) (string, error) {
	h := sha256.New()
	out := io.MultiWriter(dst, h)
	for n > 0 {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		wrote, err := io.CopyN(out, src, min(n, 1<<20))
		if err != nil {
			return "", errSnapshotIO
		}
		n -= wrote
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func inventorySite(ctx context.Context, root string) (siteManifest, error) {
	return inspectSiteFiles(ctx, root, false)
}

func inspectSiteFiles(ctx context.Context, root string, recovery bool) (siteManifest, error) {
	m := siteManifest{Format: snapshotFormat, Created: time.Now().UTC(), source: map[string]os.FileInfo{}}
	err := filepath.WalkDir(root, func(path string, item os.DirEntry, err error) error {
		if err != nil || item.Type()&os.ModeSymlink != 0 {
			return errSnapshotPath
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		name := filepath.ToSlash(rel)
		if err != nil || name != "." && !safeSnapshotName(name) {
			return errSnapshotScope
		}
		if item.IsDir() {
			if privatefile.CheckDirectory(path) != nil {
				return errSnapshotPath
			}
			return nil
		}
		if len(m.Files) >= maxSnapshotFiles {
			return errSnapshotScope
		}
		f, err := storage.OpenPrivate(path)
		if err != nil {
			return errSnapshotPath
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return errSnapshotPath
		}
		if strings.HasSuffix(name, "-journal") || strings.HasSuffix(name, "-wal") && info.Size() != 0 && (!recovery || !recoverableWAL(name)) {
			return errSnapshotScope
		}
		digest, err := copySiteBytes(ctx, io.Discard, f, info.Size())
		if err != nil {
			return err
		}
		m.Files = append(m.Files, siteEntry{Name: name, Size: info.Size(), Hash: digest})
		m.source[name] = info
		return nil
	})
	if err != nil {
		return siteManifest{}, err
	}
	slices.SortFunc(m.Files, func(a, b siteEntry) int { return strings.Compare(a.Name, b.Name) })
	path := filepath.Join(root, "control", "control.db")
	if m.source["control/control.db"] == nil || (!recovery && !cleanLocalDatabase(path)) {
		return siteManifest{}, errSnapshotScope
	}
	db, err := snapshotDatabase(path)
	if err != nil {
		return siteManifest{}, errSnapshotVerify
	}
	defer db.Close()
	if db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&m.Schema) != nil || !supportedSiteSchema(m.Schema) {
		return siteManifest{}, errSnapshotScope
	}
	return m, nil
}
