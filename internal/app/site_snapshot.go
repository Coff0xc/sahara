package app

import (
	"errors"
	"net"
	"path/filepath"
)

const snapshotFormat = "sahara-local-snapshot-v1"

var (
	errSnapshotPath    = errors.New("site snapshot requires private local directories, regular single-link files and new output names outside the site")
	errSnapshotScope   = errors.New("unsupported site files, external configuration, paired replica or unclean database; stop services and review the snapshot scope")
	errSnapshotVerify  = errors.New("site snapshot failed verification; check the key, version, archive, registration, database and account integrity")
	errSnapshotIO      = errors.New("snapshot I/O failed; check available space and private directory permissions")
	errSnapshotChanged = errors.New("site changed while taking the snapshot; stop all writers before retrying")
)

func snapshotUnder(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(rel)
}

func reserveSite(site localSite) (func(), error) {
	var listeners []net.Listener
	release := func() {
		for _, l := range listeners {
			_ = l.Close()
		}
	}
	for _, role := range localRoles {
		l, err := net.Listen("tcp4", site.address(role))
		if err != nil {
			release()
			return nil, errSiteBusy
		}
		listeners = append(listeners, l)
	}
	return release, nil
}

func stopGuard(root string) (func(), error) {
	release, err := lockSiteManifest(root, true)
	if err != nil {
		return nil, err
	}
	site, err := readLocalSite(root)
	if err != nil {
		release()
		return nil, errSnapshotScope
	}
	closePorts, err := reserveSite(site)
	if err != nil {
		release()
		return nil, err
	}
	return func() { closePorts(); release() }, nil
}
