package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// Resolve the device of the actual temporary directory. Untraceable filesystems
// (including overlay) cannot provide evidence for the block-device gate.
func rootDevice(dir string) (string, error) {
	var st unix.Stat_t
	if err := unix.Stat(dir, &st); err != nil {
		return "", err
	}
	return fmt.Sprintf("/sys/dev/block/%d:%d", unix.Major(st.Dev), unix.Minor(st.Dev)), nil
}

func blockLeaves(path string, seen map[string]bool, leaves map[string]bool) error {
	device, err := filepath.EvalSymlinks(path)
	if err != nil {
		return fmt.Errorf("cannot resolve block device %s: %w", path, err)
	}
	if _, err := os.Stat(filepath.Join(device, "partition")); err == nil {
		device = filepath.Dir(device)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if seen[device] {
		return nil
	}
	seen[device] = true
	backing, err := os.ReadDir(filepath.Join(device, "slaves"))
	if err != nil {
		return err
	}
	if len(backing) == 0 {
		if strings.Contains(device, "/virtual/") {
			return fmt.Errorf("unresolved virtual block device %s", filepath.Base(device))
		}
		leaves[filepath.Base(device)] = true
	}
	for _, entry := range backing {
		if err := blockLeaves(filepath.Join(device, "slaves", entry.Name()), seen, leaves); err != nil {
			return err
		}
	}
	return nil
}

func requireSeparateDevices(primary, replica string) error {
	a, err := rootDevice(primary)
	if err != nil {
		return err
	}
	b, err := rootDevice(replica)
	if err != nil {
		return err
	}
	return checkDeviceTrees(a, b)
}

func checkDeviceTrees(a, b string) error {
	first, second := map[string]bool{}, map[string]bool{}
	if err := blockLeaves(a, map[string]bool{}, first); err != nil {
		return err
	}
	if err := blockLeaves(b, map[string]bool{}, second); err != nil {
		return err
	}
	if len(first) == 0 || len(second) == 0 {
		return errors.New("block device ancestry is incomplete")
	}
	for leaf := range first {
		if second[leaf] {
			return fmt.Errorf("primary and replica share backing block device %s", leaf)
		}
	}
	return nil
}
