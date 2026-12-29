package terminal

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
)

// NodeBootFile belongs to the node's private terminal state directory.
// The timestamp concerns virtual time only. Authentication, deadlines and
// lifecycle observations keep their independent clocks.
const NodeBootFile = "terminal-boot.txt"

type nodeClock struct {
	read func() time.Time
	boot time.Time
}

func (tree *VirtualTree) now() time.Time      { return tree.clock.read() }
func (tree *VirtualTree) bootTime() time.Time { return tree.clock.boot }

// ReadNodeBoot validates the same bounded, canonical record for startup,
// private snapshots and fleet preflight. Read-only checks never create it.
func ReadNodeBoot(dir string) (time.Time, error) {
	file, err := storage.OpenPrivate(filepath.Join(dir, NodeBootFile))
	if err != nil {
		return time.Time{}, err
	}
	defer file.Close()
	const layout = "2006-01-02T15:04:05Z\n"
	raw, err := io.ReadAll(io.LimitReader(file, int64(len(layout)+1)))
	if err != nil {
		return time.Time{}, err
	}
	boot, err := time.Parse(layout, string(raw))
	if err != nil || len(raw) != len(layout) || boot.Year() < 1970 || boot.Format(layout) != string(raw) {
		return time.Time{}, errors.New("invalid terminal boot record")
	}
	return boot, nil
}

func loadNodeClock(dir string, read func() time.Time) (*nodeClock, error) {
	path := filepath.Join(dir, NodeBootFile)
	now := read()
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		// A new node or a pre-clock installation starts its first epoch here.
		raw := []byte(now.UTC().Format(time.RFC3339) + "\n")
		if err := privatefile.WriteExclusive(path, raw); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	boot, err := ReadNodeBoot(dir)
	if err != nil {
		return nil, err
	}
	if boot.After(now) {
		return nil, errors.New("terminal boot record is in the future")
	}
	return &nodeClock{read: read, boot: boot.In(now.Location())}, nil
}
