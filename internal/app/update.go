package app

import (
	"errors"
	"github.com/Coff0xc/sahara/internal/storage"
	"io"
	"os"
	"path/filepath"
)

var (
	errUpdateUsage = errors.New("usage: sahara update prepare|verify|stage|status|install|activate|rollback|installed --trust FILE --trust-sha256 HEX [options]")
	errUpdatePath  = errors.New("use separate private local paths for update trust, bundle and candidate cache, outside sites")
	errUpdateCache = errors.New("candidate cache is busy, incomplete, invalid or full; preserve its history and check the latest trusted backup")
)

// Never initialize update state within a site, database directory, cache
// or another version tree.
func separateUpdateRoot(path string) bool {
	for dir := filepath.Dir(path); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		for _, file := range []string{"site.json", "control.db", "outbox.db", "terminal-outbox.db", "agent-outbox.db", "agent-state.db", "ai-events.db", "trials.db", "publicai-budget.db", "operators.db", historyName, installReceiptName(1)} {
			if _, err := os.Lstat(filepath.Join(dir, file)); !errors.Is(err, os.ErrNotExist) {
				return false
			}
		}
	}
	return true
}

func readUpdateFile(path string, limit int64) ([]byte, error) {
	file, err := storage.OpenPrivate(path)
	if err != nil {
		return nil, errUpdatePath
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || len(data) == 0 || int64(len(data)) > limit {
		return nil, errUpdatePath
	}
	return data, nil
}
