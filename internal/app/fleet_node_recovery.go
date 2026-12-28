package app

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
)

// The two private role leases are held for the entire rehearsal. Only
// queue files are copied; device keys, receipt and enrollment stay put.
func (d fleetDevice) queueInventory(ctx context.Context) (siteManifest, error) {
	m := siteManifest{source: make(map[string]os.FileInfo)}
	for _, role := range fleetRoles {
		for _, suffix := range []string{"", "-wal", "-shm"} {
			name := role + "/" + fleetQueue(role) + suffix
			path := filepath.Join(d.root, filepath.FromSlash(name))
			if _, err := os.Lstat(path); suffix != "" && errors.Is(err, os.ErrNotExist) {
				continue
			}
			f, err := storage.OpenPrivate(path)
			if err != nil {
				return siteManifest{}, errFleetPath
			}
			info, err := f.Stat()
			if err != nil {
				f.Close()
				return siteManifest{}, errFleetPath
			}
			sum, err := copySiteBytes(ctx, io.Discard, f, info.Size())
			if errors.Join(err, f.Close()) != nil {
				return siteManifest{}, errFleetQueue
			}
			m.source[name] = info
			m.Files = append(m.Files, siteEntry{Name: name, Size: info.Size(), Hash: sum})
		}
	}
	return m, nil
}

func (d fleetDevice) recover(ctx context.Context) (count int, retErr error) {
	source, err := d.queueInventory(ctx)
	if err != nil {
		return 0, err
	}
	free, err := storage.Available(d.root)
	if err != nil {
		return 0, errFleetPath
	}
	var logs []siteWAL
	for _, e := range source.Files {
		if strings.HasSuffix(e.Name, "-shm") {
			continue
		}
		if e.Size > free {
			return 0, errFleetIO
		}
		free -= e.Size
		if !strings.HasSuffix(e.Name, "-wal") || e.Size == 0 {
			continue
		}
		// Space for the rehearsal and for checkpoint growth on the original.
		if e.Size > free/2 {
			return 0, errFleetIO
		}
		free -= 2 * e.Size
		frames, err := inspectSiteWAL(ctx, filepath.Join(d.root, filepath.FromSlash(e.Name)))
		if err != nil {
			return 0, err
		}
		logs = append(logs, siteWAL{name: strings.TrimSuffix(e.Name, "-wal"), frames: frames})
	}
	if len(logs) == 0 {
		return 0, errors.New("no nonempty device WAL; run fleet doctor without --recover")
	}
	if free < 64<<20 {
		return 0, errFleetIO
	}
	tmp, err := privatefile.MkdirTemp(filepath.Dir(d.root), ".fleet-recovery-")
	if err != nil {
		return 0, errFleetPath
	}
	tmpID, err := fleetDirectoryIdentity(tmp)
	if err != nil {
		return 0, errFleetIO
	}
	defer func() {
		if !fleetDirectoryUnchanged(tmp, tmpID) || os.RemoveAll(tmp) != nil {
			retErr = errors.Join(retErr, errRecoveryIncomplete)
		}
	}()
	for _, e := range source.Files {
		if !strings.HasSuffix(e.Name, "-shm") {
			if err := copyRecoveryInput(ctx, d.root, tmp, e); err != nil {
				return 0, err
			}
		}
	}
	for _, w := range logs {
		if err := applySiteWAL(ctx, tmp, w); err != nil {
			return 0, err
		}
	}
	rehearsal := d
	rehearsal.root = tmp
	for _, role := range fleetRoles {
		if _, err := rehearsal.queue(ctx, role); err != nil {
			return 0, err
		}
		if err := d.inspect(role); err != nil {
			return 0, err
		}
	}
	expected, err := rehearsal.queueInventory(ctx)
	if err != nil {
		return 0, err
	}
	current, err := d.queueInventory(ctx)
	if err != nil || !source.unchanged(current) {
		return 0, errSnapshotChanged
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if !d.unchanged() {
		return 0, errSnapshotChanged
	}
	for _, w := range logs {
		if err := applySiteWAL(ctx, d.root, w); err != nil {
			return 0, errRecoveryIncomplete
		}
	}
	final, err := d.queueInventory(ctx)
	if err != nil || !sameRecoveredFiles(expected, final) || !d.unchanged() {
		return 0, errRecoveryIncomplete
	}
	return len(logs), nil
}
