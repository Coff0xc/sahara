package app

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"filippo.io/age"
	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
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

func encodeSiteArchive(ctx context.Context, root, path, pass string, m siteManifest) error {
	raw, err := json.Marshal(m)
	if err != nil || len(raw) > maxSnapshotManifest {
		return errSnapshotScope
	}
	free, err := storage.Available(filepath.Dir(path))
	if err != nil {
		return errSnapshotIO
	}
	for _, entry := range m.Files {
		if entry.Size > free {
			return errSnapshotIO
		}
		free -= entry.Size
	}
	if free < 64<<20 {
		return errSnapshotIO
	}
	f, err := privatefile.CreateExclusive(path)
	if err != nil {
		return errSnapshotIO
	}
	defer f.Close()
	recipient, err := age.NewScryptRecipient(pass)
	if err != nil {
		return errSnapshotIO
	}
	recipient.SetWorkFactor(snapshotWorkFactor)
	encrypted, err := age.Encrypt(f, recipient)
	if err != nil {
		return errSnapshotIO
	}
	tarOut := tar.NewWriter(encrypted)
	header := func(name string, size int64) error {
		return tarOut.WriteHeader(&tar.Header{Name: name, Size: size, Typeflag: tar.TypeReg, Mode: 0600, Format: tar.FormatPAX})
	}
	if header("manifest.json", int64(len(raw))) != nil {
		return errSnapshotIO
	}
	if _, err := tarOut.Write(raw); err != nil {
		return errSnapshotIO
	}
	for _, entry := range m.Files {
		if err := header(entry.Name, entry.Size); err != nil {
			return errSnapshotIO
		}
		src, err := storage.OpenPrivate(filepath.Join(root, filepath.FromSlash(entry.Name)))
		if err != nil {
			return errSnapshotChanged
		}
		digest, err := copySiteBytes(ctx, tarOut, src, entry.Size)
		_ = src.Close()
		if err != nil {
			return err
		}
		if digest != entry.Hash {
			return errSnapshotChanged
		}
	}
	if tarOut.Close() != nil || encrypted.Close() != nil || f.Sync() != nil || f.Close() != nil {
		return errSnapshotIO
	}
	return nil
}

func readSnapshotManifest(tr *tar.Reader, cipherBytes int64) (siteManifest, error) {
	var m siteManifest
	hdr, err := tr.Next()
	if err != nil || hdr.Name != "manifest.json" || hdr.Typeflag != tar.TypeReg || hdr.Size < 1 || hdr.Size > maxSnapshotManifest {
		return m, errSnapshotVerify
	}
	raw, err := io.ReadAll(tr)
	if err != nil || int64(len(raw)) != hdr.Size || canonical.ValidateUniqueJSONKeys(raw) != nil {
		return m, errSnapshotVerify
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&m) != nil || m.Format != snapshotFormat || !supportedSiteSchema(m.Schema) || m.Created.IsZero() || m.Created.After(time.Now().Add(5*time.Minute)) || len(m.Files) == 0 || len(m.Files) > maxSnapshotFiles {
		return m, errSnapshotVerify
	}
	canonicalBytes, err := json.Marshal(m)
	if err != nil || !bytes.Equal(canonicalBytes, raw) {
		return m, errSnapshotVerify
	}
	previous := ""
	seen := map[string]bool{}
	for _, e := range m.Files {
		key := strings.ToLower(e.Name)
		if e.Name <= previous || !safeSnapshotName(e.Name) || seen[key] || len(e.Hash) != 64 || e.Size < 0 || e.Size > cipherBytes {
			return m, errSnapshotVerify
		}
		seen[key] = true
		previous = e.Name
		cipherBytes -= e.Size
	}
	return m, nil
}

// An empty stage checks the encrypted stream against the already validated
// source manifest. A private stage is used for independent recovery rehearsals.
func decodeSiteArchive(ctx context.Context, path, stage, pass string) (siteManifest, error) {
	return decodeScopedArchive(ctx, path, stage, pass, nil)
}

// Additional consumers of the same age container can constrain the file
// inventory before any plaintext file is created. The stage is disposable
// until the entire ciphertext has been authenticated through EOF.
func decodeScopedArchive(ctx context.Context, path, stage, pass string, scope func(siteManifest) error) (siteManifest, error) {
	var empty siteManifest
	f, err := storage.OpenPrivate(path)
	if err != nil {
		return empty, errSnapshotPath
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return empty, errSnapshotIO
	}
	if stage != "" {
		free, err := storage.Available(stage)
		if err != nil || free-info.Size() < 64<<20 {
			return empty, errSnapshotIO
		}
	}
	identity, err := age.NewScryptIdentity(pass)
	if err != nil {
		return empty, errSnapshotVerify
	}
	identity.SetMaxWorkFactor(snapshotWorkFactor)
	plaintext, err := age.Decrypt(f, identity)
	if err != nil {
		return empty, errSnapshotVerify
	}
	tr := tar.NewReader(plaintext)
	m, err := readSnapshotManifest(tr, info.Size())
	if err != nil {
		return empty, errSnapshotVerify
	}
	if scope != nil {
		if err := scope(m); err != nil {
			return empty, err
		}
	}
	for _, entry := range m.Files {
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		h, err := tr.Next()
		if err != nil || h.Name != entry.Name || h.Size != entry.Size || h.Typeflag != tar.TypeReg || h.Linkname != "" || h.Mode != 0600 {
			return empty, errSnapshotVerify
		}
		var dest io.Writer = io.Discard
		var out *os.File
		if stage != "" {
			name := filepath.Join(stage, filepath.FromSlash(entry.Name))
			if privatefile.MkdirAll(filepath.Dir(name)) != nil {
				return empty, errSnapshotIO
			}
			out, err = privatefile.CreateExclusive(name)
			if err != nil {
				return empty, errSnapshotIO
			}
			dest = out
		}
		digest, err := copySiteBytes(ctx, dest, tr, entry.Size)
		if out != nil && out.Close() != nil {
			return empty, errSnapshotIO
		}
		if err != nil || digest != entry.Hash {
			return empty, errSnapshotVerify
		}
	}
	if _, err := tr.Next(); err != io.EOF {
		return empty, errSnapshotVerify
	}
	// The tar end marker alone cannot authenticate the final age chunk. Reject
	// both trailing plaintext and any error reported while reaching true EOF.
	if n, err := io.ReadFull(plaintext, make([]byte, 1)); n != 0 || err != io.EOF {
		return empty, errSnapshotVerify
	}
	return m, nil
}
