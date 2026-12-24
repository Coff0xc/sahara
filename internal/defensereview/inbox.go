package defensereview

import (
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/Coff0xc/sahara/internal/casework"
)

// Inbox watches an operator-owned directory of atomically published, immutable
// signed cases. The queue, not this small metadata cache, provides idempotency.
type Inbox struct {
	root     *os.Root
	accepted map[string]os.FileInfo
}

type Intake struct {
	Tasks    []string `json:"admitted_task_ids,omitempty"`
	Rejected int      `json:"rejected_files"`
}

func OpenInbox(path string) (*Inbox, error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	return &Inbox{root: root, accepted: map[string]os.FileInfo{}}, nil
}
func (in *Inbox) Close() error { return in.root.Close() }

// Scan is called serially by the architect. Invalid entries never prevent
// other files from being evaluated. No input file is modified or removed.
func (in *Inbox) Scan(ctx context.Context, q *Queue) (Intake, error) {
	var result Intake
	dir, err := in.root.Open(".")
	if err != nil {
		return result, err
	}
	names, err := dir.Readdirnames(queueCapacity + 1)
	if err == io.EOF {
		err = nil
	}
	if err = errors.Join(err, dir.Close()); err != nil {
		return result, err
	}
	if len(names) > queueCapacity {
		return result, errors.New("review inbox exceeds 128 entries")
	}
	slices.Sort(names)
	current := make(map[string]os.FileInfo, len(names))
	for _, name := range names {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		info, err := in.root.Lstat(name)
		if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > casework.MaxBundleBytes {
			result.Rejected++
			continue
		}
		if sameEntry(in.accepted[name], info) {
			current[name] = info
			continue
		}
		raw, err := in.read(name, info)
		if err != nil {
			result.Rejected++
			continue
		}
		task, err := q.Enqueue(ctx, raw, "")
		if err != nil {
			if errors.Is(err, ErrQueueCapacity) {
				return result, err
			}
			result.Rejected++
			continue
		}
		current[name] = info
		result.Tasks = append(result.Tasks, task.ID)
	}
	in.accepted = current
	return result, ctx.Err()
}

func sameEntry(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

func (in *Inbox) read(name string, expected os.FileInfo) ([]byte, error) {
	f, err := in.root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !sameEntry(expected, actual) {
		return nil, errors.New("inbox file changed while opening")
	}
	data, err := io.ReadAll(io.LimitReader(f, casework.MaxBundleBytes+1))
	if err != nil {
		return nil, err
	}
	after, err := f.Stat()
	if err != nil || !sameEntry(expected, after) || int64(len(data)) != expected.Size() {
		return nil, errors.New("inbox file changed during intake")
	}
	return data, nil
}
