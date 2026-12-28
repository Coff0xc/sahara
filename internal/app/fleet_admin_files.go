package app

import (
	"errors"
	"os"
	"path/filepath"
)

const fleetAdminManifest = "batch.fleet.json"

var (
	errFleetAdminPath = errors.New("expected private local paths outside managed state and other batches, prepare requires a new output directory")
	errFleetAdminIO   = errors.New("could not publish and verify all fleet files, keep any partial output private and do not activate it")
)

func fleetAdminPath(name string, newOnly bool) (string, error) {
	path, err := fleetPath(name, newOnly)
	if err != nil {
		return "", errFleetAdminPath
	}
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		if _, err := os.Lstat(filepath.Join(dir, fleetAdminManifest)); !errors.Is(err, os.ErrNotExist) {
			return "", errFleetAdminPath
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	return path, nil
}
