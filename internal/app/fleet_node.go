package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const (
	fleetNodeFormat   = "sahara-fleet-install-v1"
	fleetNodeManifest = "fleet-node.json"
	fleetNodeBundle   = "enrollment.age"
	fleetNodeHostKey  = "ssh_host_ed25519_key"
)

var (
	errFleetArgs   = errors.New("invalid fleet device arguments; use fleet keygen, install, doctor or serve sensor|terminal")
	errFleetPath   = errors.New("use private local files, a separate *.key, and a dedicated device directory outside managed state; install never replaces an existing directory")
	errFleetAuth   = errors.New("cannot verify device receipt, directory, clock, enrollment or key; check the original device and trusted deployment records")
	errFleetConfig = errors.New("invalid device identity, secrets or ports; choose distinct local ports outside reserved services")
	errFleetPort   = errors.New("cannot reserve loopback ports; stop conflicting local services or check the installation")
	errFleetBusy   = errors.New("device role is busy or its private lease cannot be verified; stop the role before maintenance")
	errFleetQueue  = errors.New("device queue or role identity failed verification; preserve all files for offline investigation")
	errFleetHot    = errors.New("unexpected SQLite sidecars; preserve the complete device and use fleet doctor --recover for a committed WAL")
	errFleetIO     = errors.New("device installation incomplete; preserve any partial directory and use a new target")
)

// Keep device keys, data and imported bundles outside any managed state.
// The final component is checked separately for exclusive creation or open.
func fleetPath(name string, newOnly bool) (string, error) {
	if strings.TrimSpace(name) == "" {
		return "", errFleetPath
	}
	path, err := snapshotPath(name, newOnly)
	if err != nil {
		return "", errFleetPath
	}
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		for _, marker := range []string{"site.json", fleetNodeManifest, "control.db", "outbox.db", "terminal-outbox.db", "role.lock"} {
			if _, err := os.Lstat(filepath.Join(dir, marker)); !errors.Is(err, os.ErrNotExist) {
				return "", errFleetPath
			}
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	return path, nil
}
