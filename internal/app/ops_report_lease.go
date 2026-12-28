package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
)

// Reporting checks the source before and after the read. WAL-mode readers use normal
// SQLite locking. A silent or interrupted writer is not evidence that a file
// is cold: require the same exclusive locks as offline maintenance.
type opsReportLease struct {
	release func()
	offline bool
	main    os.FileInfo
	wal     os.FileInfo
	shm     os.FileInfo
	locked  []retentionInput
}

func (s *opsReportLease) close() {
	if s.release != nil {
		s.release()
		s.release = nil
	}
}

// Retain the existing rolling mode for implicit or environment-only
// configurations and active centers. Guard explicitly named stopped sites
// and independent centers with a private profile in the same way as the
// calendar mode. No legacy fallback after failing to acquire those locks.
func (c opsOptions) coldReportSource(state string) bool {
	if c.site == "" && c.state == "" || !standaloneQuiet(filepath.Join(state, "control.db")) {
		return false
	}
	_, err := os.Lstat(filepath.Join(state, ".env"))
	return c.site != "" || !errors.Is(err, os.ErrNotExist)
}

func (c opsOptions) reportAccess(ctx context.Context) (*opsReportLease, error) {
	state := c.state
	if c.site != "" {
		state = filepath.Join(c.site, "control")
	}
	state, err := storage.CanonicalDirectory(state)
	if err != nil {
		return nil, errReportRead
	}
	if c.site == "" {
		if _, err := os.Lstat(filepath.Join(state, "site.json")); !errors.Is(err, os.ErrNotExist) {
			return nil, errReportLease
		}
		root := filepath.Dir(state)
		if _, err := os.Lstat(filepath.Join(root, "site.json")); !errors.Is(err, os.ErrNotExist) {
			// Legacy --state-dir may point directly at managed control.
			if c.period != "" || err != nil || !strings.EqualFold(filepath.Base(state), "control") {
				return nil, errReportLease
			}
			c.site = root
		}
	}
	path := filepath.Join(state, "control.db")
	offline := standaloneQuiet(path)
	var release func()
	if c.site != "" {
		release, err = lockSiteManifest(c.site, offline)
	} else {
		release, err = holdSiteAccess("", state)
	}
	if err != nil {
		return nil, err
	}
	scope := &opsReportLease{offline: offline, release: release}
	if offline || c.site == "" {
		unlock, err := controlProfileLease(state, offline)
		if err != nil {
			scope.close()
			return nil, errReportLease
		}
		scope.release = func() { unlock(); release() }
	}
	if err := scope.bind(ctx, path, c.site); err != nil {
		scope.close()
		return nil, err
	}
	return scope, nil
}

func (s *opsReportLease) bind(ctx context.Context, path, site string) error {
	main, err := privatefile.StatRegular(path)
	if err != nil || main.Size() <= 0 {
		return errReportRead
	}
	s.main = main
	if !s.offline {
		s.wal, err = privatefile.StatRegular(path + "-wal")
		if err == nil {
			s.shm, err = privatefile.StatRegular(path + "-shm")
		}
		if err != nil || !s.matches(ctx, path) {
			return errReportState
		}
		return nil
	}
	if !standaloneQuiet(path) {
		return errReportState
	}
	files := []string{filepath.Join(filepath.Dir(path), ".env")}
	if site != "" {
		files = append(files, filepath.Join(site, "site.json"))
	}
	for _, name := range files {
		input, err := readRetentionInput(ctx, name, 64<<10)
		if err != nil {
			return errReportState
		}
		s.locked = append(s.locked, input)
	}
	return nil
}

func (s *opsReportLease) matches(ctx context.Context, path string) bool {
	main, err := privatefile.StatRegular(path)
	if s.release == nil || err != nil || !os.SameFile(main, s.main) {
		return false
	}
	if !s.offline {
		// Writers may append or checkpoint; a replaced/missing companion
		// indicates a handoff. Reject that result and retry in steady state.
		wal, walErr := privatefile.StatRegular(path + "-wal")
		shm, shmErr := privatefile.StatRegular(path + "-shm")
		_, journalErr := os.Lstat(path + "-journal")
		return walErr == nil && shmErr == nil && errors.Is(journalErr, os.ErrNotExist) &&
			os.SameFile(wal, s.wal) && os.SameFile(shm, s.shm)
	}
	if !standaloneQuiet(path) || len(s.locked) == 0 || main.Size() != s.main.Size() || !main.ModTime().Equal(s.main.ModTime()) {
		return false
	}
	for _, input := range s.locked {
		if !input.unchanged(ctx) {
			return false
		}
	}
	return standaloneQuiet(path)
}
