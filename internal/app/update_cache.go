package app

import (
	"errors"
	"os"
	"runtime"
)

const (
	historyName     = "sahara-update.history"
	historyHeader   = "sahara-update-history-v1\n"
	maxHistory      = 512
	maxHistoryBytes = 64 << 10
	stagedName      = "candidate.bin"
)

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
