package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/updates"
)

const (
	historyName     = "sahara-update.history"
	historyHeader   = "sahara-update-history-v1\n"
	maxHistory      = 512
	maxHistoryBytes = 64 << 10
	stagedName      = "candidate.bin"
)

type updateHistory struct {
	count    int
	digest   string
	latest   updates.Manifest
	records  map[uint64]string
	file     *os.File
	size     int64
	accepted int64
	content  string
	location updateLocation
}

// Capture identities from open directories before inspecting or copying a
// release. A path-based stat alone can resolve its identity lazily on Windows.
type updateLocation struct {
	path        string
	parent, dir os.FileInfo
}

func pinUpdateLocation(path string) (updateLocation, error) {
	parent, err := fleetDirectoryIdentity(filepath.Dir(path))
	if err != nil {
		return updateLocation{}, errUpdatePath
	}
	l := updateLocation{path: path, parent: parent}
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return l, nil
	}
	l.dir, err = fleetDirectoryIdentity(path)
	return l, err
}

func (l updateLocation) unchanged() bool {
	path, err := snapshotPath(l.path, false)
	if err != nil || path != l.path || !fleetDirectoryUnchanged(filepath.Dir(path), l.parent) {
		return false
	}
	if l.dir == nil {
		_, err := os.Lstat(path)
		return errors.Is(err, os.ErrNotExist)
	}
	return fleetDirectoryUnchanged(path, l.dir)
}

func (l *updateLocation) mkdir() bool {
	if l.dir != nil || !l.unchanged() {
		return false
	}
	parent, err := os.OpenRoot(filepath.Dir(l.path))
	if err != nil {
		return false
	}
	defer parent.Close()
	if info, err := parent.Stat("."); err != nil || !os.SameFile(info, l.parent) || makePrivateDir(parent, l.path) != nil {
		return false
	}
	child, err := parent.Stat(filepath.Base(l.path))
	l.dir, _ = fleetDirectoryIdentity(l.path)
	return err == nil && l.dir != nil && os.SameFile(child, l.dir) && l.unchanged()
}

// Verify the complete journal and the exact locked file again. A matching
// byte length is insufficient to detect a concurrent same-length rewrite.
func (h updateHistory) unchanged() bool {
	if !h.location.unchanged() {
		return false
	}
	if h.file == nil {
		return h.location.dir == nil
	}
	f, err := storage.OpenPrivate(filepath.Join(h.location.path, historyName))
	if err != nil {
		return false
	}
	defer f.Close()
	current, err := f.Stat()
	original, statErr := h.file.Stat()
	if err != nil || statErr != nil || !os.SameFile(current, original) || current.Size() != h.size {
		return false
	}
	data, err := io.ReadAll(io.LimitReader(f, maxHistoryBytes+1))
	return err == nil && int64(len(data)) == h.size && updates.Digest(data) == h.content && h.location.unchanged()
}

func candidateDir(root string, sequence uint64) string {
	return filepath.Join(root, fmt.Sprintf("candidate-%020d", sequence))
}

func historyLine(sequence uint64, accepted int64, digest string) string {
	return fmt.Sprintf("%d %d %s\n", sequence, accepted, digest)
}

// Existing directories must be initialized update caches, never arbitrary
// empty directories. Verification of the first release is entirely read-only.
func (o updateOptions) history(ctx context.Context) (updateHistory, func(), error) {
	h := updateHistory{location: o.cacheLocation}
	if err := ctx.Err(); err != nil {
		return h, nil, err
	}
	if !h.location.unchanged() || !separateUpdateRoot(o.cache) {
		return h, nil, errUpdateCache
	}
	path := filepath.Join(o.cache, historyName)
	if h.location.dir == nil {
		if o.op != "stage" {
			return h, func() {}, nil
		}
		if !o.trustUnchanged() {
			return h, nil, updates.ErrTrust
		}
		if !h.location.mkdir() || privatefile.WriteExclusive(path, []byte(historyHeader)) != nil || syncUpdateDir(filepath.Dir(o.cache)) != nil {
			return h, nil, errUpdateCache
		}
	}
	if privatefile.CheckDirectory(o.cache) != nil {
		return h, nil, errUpdateCache
	}
	f, err := storage.OpenPrivate(path)
	if err != nil {
		return h, nil, errUpdateCache
	}
	if err := lockSiteFile(f, o.op == "stage"); err != nil {
		f.Close()
		return h, nil, errUpdateCache
	}
	release := func() { unlockSiteFile(f); _ = f.Close() }
	h.file = f
	if err := o.readHistory(&h); err != nil {
		release()
		return h, nil, err
	}
	if !h.unchanged() {
		release()
		return h, nil, errUpdateCache
	}
	return h, release, nil
}

func (o updateOptions) readHistory(h *updateHistory) error {
	h.records = make(map[uint64]string)
	data, err := io.ReadAll(io.LimitReader(h.file, maxHistoryBytes+1))
	if err != nil || len(data) > maxHistoryBytes || !strings.HasPrefix(string(data), historyHeader) || data[len(data)-1] != '\n' {
		return errUpdateCache
	}
	h.size = int64(len(data))
	h.content = updates.Digest(data)
	records := strings.TrimSuffix(string(data[len(historyHeader):]), "\n")
	if records != "" {
		for _, line := range strings.Split(records, "\n") {
			fields := strings.Fields(line)
			if len(fields) != 3 || h.count >= maxHistory {
				return errUpdateCache
			}
			sequence, e1 := strconv.ParseUint(fields[0], 10, 64)
			when, e2 := strconv.ParseInt(fields[1], 10, 64)
			if e1 != nil || e2 != nil || when < h.accepted || when > time.Now().Unix() || historyLine(sequence, when, fields[2]) != line+"\n" {
				return errUpdateCache
			}
			dir := candidateDir(o.cache, sequence)
			if privatefile.CheckDirectory(dir) != nil {
				return errUpdateCache
			}
			raw, _, m, err := readSignedManifest(dir, o.trust)
			if err != nil || m.Sequence != sequence || updates.Digest(raw) != fields[2] || m.Issued.Unix() > when || !time.Unix(when, 0).Before(m.Expires) || h.count > 0 && m.Follows(h.latest) != nil {
				return errUpdateCache
			}
			h.latest, h.digest, h.accepted = m, fields[2], when
			h.records[sequence] = fields[2]
			h.count++
		}
	}
	// Refuse truncated histories and orphaned directories left by a crash.
	root, err := os.Open(o.cache)
	if err != nil {
		return errUpdateCache
	}
	defer root.Close()
	names, err := root.Readdirnames(maxHistory + 2)
	if err != nil || len(names) != h.count+1 {
		return errUpdateCache
	}
	return nil
}

func syncUpdateDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

func (o updateOptions) stage(ctx context.Context, c updateCandidate, h updateHistory) error {
	if !h.unchanged() {
		return errUpdateCache
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	space, err := storage.Available(o.cache)
	if err != nil || space < c.entry.Bytes+(1<<20) || h.count >= maxHistory {
		return errUpdateCache
	}
	tmp, err := privatefile.MkdirTemp(o.cache, ".incoming-")
	if err != nil {
		return errUpdateCache
	}
	tmpIdentity, err := fleetDirectoryIdentity(tmp)
	if err != nil {
		return errUpdateCache
	}
	stable := func() bool {
		return h.location.unchanged() && fleetDirectoryUnchanged(tmp, tmpIdentity)
	}
	// Remove only files this transaction created and never a published release.
	files := map[string][]byte{updates.ManifestName: c.raw, updates.SignatureName: c.sig, updates.ProvenanceName: c.provenance, updates.SumsName: c.sums}
	published := false
	defer func() {
		if !published && stable() {
			for name := range files {
				_ = os.Remove(filepath.Join(tmp, name))
			}
			_ = os.Remove(filepath.Join(tmp, stagedName))
			_ = os.Remove(tmp)
		}
	}()
	for name, raw := range files {
		if !stable() || privatefile.WriteExclusive(filepath.Join(tmp, name), raw) != nil {
			return errUpdateCache
		}
	}
	dst := filepath.Join(tmp, stagedName)
	if !stable() {
		return errUpdateCache
	}
	f, err := privatefile.CreateExclusive(dst)
	if err != nil {
		return errUpdateCache
	}
	copyErr := c.program(ctx, filepath.Join(o.bundle, c.entry.Name), f)
	closeErr := errors.Join(f.Sync(), f.Close())
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil || !stable() || syncUpdateDir(tmp) != nil {
		return errUpdateCache
	}
	staged, err := loadUpdate(tmp, o.trust)
	if err != nil || updates.Digest(staged.raw) != updates.Digest(c.raw) {
		return errUpdateCache
	}
	if err := staged.program(ctx, dst, io.Discard); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := staged.current(); err != nil {
		return err
	}
	if !o.trustUnchanged() {
		return updates.ErrTrust
	}
	if !stable() || !h.unchanged() {
		return errUpdateCache
	}
	final := candidateDir(o.cache, c.manifest.Sequence)
	if _, err := os.Lstat(final); !errors.Is(err, os.ErrNotExist) {
		return errUpdateCache
	}
	// Append only to the same private journal that is currently locked.
	log, err := os.OpenFile(filepath.Join(o.cache, historyName), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return errUpdateCache
	}
	defer log.Close()
	current, err := log.Stat()
	original, statErr := h.file.Stat()
	if err != nil || statErr != nil || !os.SameFile(current, original) || current.Size() != h.size {
		return errUpdateCache
	}
	accepted := time.Now().UTC()
	if accepted.Unix() < h.accepted || accepted.Before(c.manifest.Issued) || !accepted.Before(c.manifest.Expires) {
		return updates.ErrPolicy
	}
	if os.Rename(tmp, final) != nil {
		return errUpdateCache
	}
	published = true
	if !h.location.unchanged() || !fleetDirectoryUnchanged(final, tmpIdentity) || !h.unchanged() {
		return errUpdateCache
	}
	line := historyLine(c.manifest.Sequence, accepted.Unix(), updates.Digest(c.raw))
	n, err := io.WriteString(log, line)
	if err != nil || n != len(line) || log.Sync() != nil || syncUpdateDir(o.cache) != nil {
		return errUpdateCache
	}
	if _, err := h.file.Seek(0, io.SeekStart); err != nil {
		return errUpdateCache
	}
	committed := updateHistory{file: h.file, location: h.location}
	if o.readHistory(&committed) != nil || !committed.unchanged() || committed.count != h.count+1 || committed.digest != updates.Digest(c.raw) || !o.trustUnchanged() {
		return errUpdateCache
	}
	return nil
}
