package app

import (
	"errors"
	"os"
)

// A plain byte copy would drop the platform's source zone stream.
func wizardCopyAllowed(source, _ string) bool {
	zone, err := os.Open(source + ":Zone.Identifier")
	if err == nil {
		_ = zone.Close()
		return false
	}
	return errors.Is(err, os.ErrNotExist)
}
