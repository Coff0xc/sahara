package worldruntime

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

// Inspection reads only the coordinator registry. It never opens a world,
// starts a listener or contacts a running application.
type Inspection struct {
	Runtime     RuntimeStatus
	AsOf        time.Time
	Transitions []Observation
	Total       int64
	OlderBefore int64
}

func openObserver(path string) (*sql.DB, error) {
	return connectDB(path, url.Values{"mode": {"ro"}, "_pragma": {"query_only(1)", "trusted_schema(OFF)", "busy_timeout(300)"}})
}

// Inspect reads the plan, epoch, watermarks and one page of transitions at
// the same SQLite snapshot. A sequence cursor remains stable across appends.
func Inspect(ctx context.Context, root string, before int64) (Inspection, error) {
	if !filepath.IsAbs(root) || root != filepath.Clean(root) || !localVolume(root) || before < 0 || before > maxEvents {
		return Inspection{}, ErrRuntime
	}
	store, err := openRegistry(ctx, root, openObserver)
	if err != nil {
		return Inspection{}, err
	}
	defer store.Close()
	tx, err := store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Inspection{}, err
	}
	defer tx.Rollback()
	status, err := statusTx(ctx, tx, true)
	if err != nil {
		return Inspection{}, err
	}
	var out Inspection
	var count int64
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*), COALESCE(MAX(sequence),0) FROM runtime_events").Scan(&count, &out.Total); err != nil || count != out.Total || count > maxEvents {
		return Inspection{}, ErrRuntime
	}
	end := count
	if before != 0 {
		if before > count {
			return Inspection{}, ErrRuntime
		}
		end = before - 1
	}
	const page = 16
	after := max(0, end-page)
	if after > 0 {
		out.OlderBefore = after + 1
	}
	out.Transitions = []Observation{}
	if end > 0 {
		out.Transitions, err = historyPage(ctx, tx, after, int(end-after))
		if err != nil || int64(len(out.Transitions)) != end-after {
			return Inspection{}, ErrRuntime
		}
	}
	// Check both locks while the read transaction still pins the epoch.
	held := status.Epoch > 0
	for _, name := range []string{LockName, EpochLockName(status.Epoch)} {
		if !held {
			break
		}
		held, err = controllerLockHeld(filepath.Join(root, name))
		if err != nil {
			return Inspection{}, err
		}
	}
	out.AsOf = time.Now().UTC()
	out.Runtime = Describe(status, held, out.AsOf)
	return out, nil
}

func controllerLockHeld(path string) (bool, error) {
	info, err := privatefile.StatRegular(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	file, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(opened, info) {
		return false, ErrRuntime
	}
	// A successful nonblocking shared probe is released on close.
	return probeControllerLock(file)
}
