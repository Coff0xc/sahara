package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
)

var errSiteBusy = errors.New("cannot lock a private site manifest; stop all services and retry without concurrent maintenance")

// Every participating service and maintenance operation takes a shared lock.
// The snapshot holds an exclusive lock from inventory until publication.
func holdSiteAccess(site, state string) (func(), error) {
	return holdManagedAccess(site, state, false)
}

func holdStandaloneServeAccess(state string) (func(), error) {
	return holdManagedAccess("", state, true)
}

func holdManagedAccess(site, state string, manual bool) (func(), error) {
	acquire := func(root string) (func(), error) {
		if !manual {
			return lockSiteManifest(root, false)
		}
		groupRelease, err := lockSupervisor(root, false)
		if err != nil {
			return nil, err
		}
		release, err := lockSiteManifest(root, false)
		if err != nil {
			groupRelease()
			return nil, err
		}
		return func() { release(); groupRelease() }, nil
	}
	if site == "" {
		noLock := func() {}
		if state == "" {
			return noLock, nil
		}
		dir, err := filepath.Abs(state)
		if err != nil {
			return nil, errSiteBusy
		}
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			dir = resolved
		}
		for _, parent := range []string{dir, filepath.Dir(dir)} {
			if _, err := os.Lstat(filepath.Join(parent, fleetNodeManifest)); !errors.Is(err, os.ErrNotExist) {
				return nil, errors.New("fleet device state requires the authenticated fleet command")
			}
		}
		if _, err := privatefile.StatRegular(filepath.Join(dir, "site.json")); err == nil {
			return acquire(dir)
		}
		switch strings.ToLower(filepath.Base(dir)) {
		case "control", "sensor", "terminal":
			site = filepath.Dir(dir)
			if _, err := os.Lstat(filepath.Join(site, "site.json")); errors.Is(err, os.ErrNotExist) {
				return noLock, nil
			}
		default:
			return noLock, nil
		}
	}
	return acquire(site)
}

func lockSiteManifest(root string, exclusive bool) (func(), error) {
	release, err := lockRawSiteManifest(root, exclusive)
	if err != nil {
		return nil, err
	}
	// Check while holding the lease so a concurrent disable cannot race a
	// direct --state-dir launch or a maintenance action.
	if err := requireSiteActive(root); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

func lockRawSiteManifest(root string, exclusive bool) (func(), error) {
	if privatefile.CheckDirectory(root) != nil {
		return nil, errSiteBusy
	}
	path := filepath.Join(root, "site.json")
	file, err := storage.OpenPrivate(path)
	if err != nil {
		return nil, errSiteBusy
	}
	if err := lockSiteFile(file, exclusive); err != nil {
		file.Close()
		return nil, errSiteBusy
	}
	release := func() { unlockSiteFile(file); _ = file.Close() }
	current, err := privatefile.StatRegular(path)
	opened, statErr := file.Stat()
	if err != nil || statErr != nil || !os.SameFile(current, opened) {
		release()
		return nil, errSiteBusy
	}
	return release, nil
}
