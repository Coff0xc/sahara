//go:build !linux

package main

import "errors"

func requireSeparateDevices(primary, replica string) error {
	return errors.New("block device ancestry checks require Linux sysfs")
}
