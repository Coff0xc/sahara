package quarantine

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/google/uuid"
)

// Request describes one operation. Clients must refresh the head before
// modifying state, and reuse it when following a paginated listing.
type Request struct {
	Action, Directory, Key, Custodian        string
	CapacityMiB, RetentionDays               int
	Head, ID, EventID, Input, SHA256, Review string
	Filter                                   string
	AsOf                                     time.Time
	Offset, Limit                            int
}

func (q Request) readonly() bool {
	return q.Action == "verify" || q.Action == "list" || q.Action == "show"
}

func (q Request) validate() error {
	want := Request{Directory: q.Directory, Key: q.Key, Action: q.Action}
	if !absolute(q.Directory) || !absolute(q.Key) || !strings.HasSuffix(q.Key, ".qkey") ||
		!separate(q.Directory, filepath.Dir(q.Key)) {
		return ErrPrivate
	}
	if q.Action != "init" {
		if (!q.readonly() || q.Head != "" || q.Offset != 0) && !pin(q.Head) {
			return ErrRequest
		}
		want.Head = q.Head
	}
	switch q.Action {
	case "init":
		if !validLimits(q.CapacityMiB, q.RetentionDays) {
			return ErrRequest
		}
		want.CapacityMiB, want.RetentionDays = q.CapacityMiB, q.RetentionDays
	case "import", "analysis":
		suffix := ".sample"
		if q.Action == "analysis" {
			suffix = ".analysis.json"
		}
		if !absolute(q.Input) || !strings.HasSuffix(q.Input, suffix) || !separate(q.Directory, filepath.Dir(q.Input)) ||
			!separate(filepath.Dir(q.Key), filepath.Dir(q.Input)) {
			return ErrPrivate
		}
		if !pin(q.SHA256) || q.Custodian != "" && !id(q.Custodian) {
			return ErrRequest
		}
		if q.Action == "analysis" {
			if !id(q.ID) || !id(q.Custodian) {
				return ErrRequest
			}
			want.ID = q.ID
		} else {
			if !id(q.EventID) {
				return ErrRequest
			}
			want.EventID = q.EventID
		}
		want.Input, want.SHA256, want.Custodian = q.Input, q.SHA256, q.Custodian
	case "list":
		if q.Offset < 0 || q.Offset > MaxSamples || q.Limit < 1 || q.Limit > 100 ||
			q.Offset > 0 && q.AsOf.IsZero() || !q.AsOf.IsZero() && !pin(q.Head) {
			return ErrRequest
		}
		want.AsOf = q.AsOf
		switch q.Filter {
		case "all", "retained", "pending", "held", "due", "eligible", "expired":
		default:
			return ErrRequest
		}
		if q.EventID != "" && !id(q.EventID) || q.SHA256 != "" && !pin(q.SHA256) {
			return ErrRequest
		}
		want.Offset, want.Limit, want.Filter, want.EventID, want.SHA256 = q.Offset, q.Limit, q.Filter, q.EventID, q.SHA256
	case "show", "hold", "unhold", "review", "expire":
		if !id(q.ID) {
			return ErrRequest
		}
		want.ID = q.ID
		if q.Action == "expire" {
			if !pin(q.SHA256) {
				return ErrRequest
			}
			want.SHA256 = q.SHA256
		}
		if q.Action == "review" {
			if !validReview(q.Review) {
				return ErrRequest
			}
			want.Review = q.Review
		}
	case "verify":
	default:
		return ErrRequest
	}
	if q != want {
		return ErrRequest
	}
	return nil
}

func absolute(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && filepath.Dir(path) != path &&
		!strings.HasPrefix(filepath.ToSlash(path), "//") && !strings.ContainsAny(filepath.Base(path), ":\\\x00")
}

func separate(a, b string) bool {
	if strings.EqualFold(a, b) {
		return false
	}
	if r, err := filepath.Rel(a, b); err == nil && filepath.IsLocal(r) {
		return false
	}
	if r, err := filepath.Rel(b, a); err == nil && filepath.IsLocal(r) {
		return false
	}
	return true
}

func checkedDir(path string) bool {
	resolved, err := storage.CanonicalDirectory(path)
	return err == nil && resolved == path
}

func readBounded(file string, limit int64) ([]byte, error) {
	if !checkedDir(filepath.Dir(file)) {
		return nil, ErrPrivate
	}
	f, err := storage.OpenPrivate(file)
	if err != nil {
		return nil, ErrPrivate
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() <= 0 || st.Size() > limit {
		return nil, ErrDigest
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	after, e := privatefile.StatRegular(file)
	if err != nil || e != nil || !os.SameFile(st, after) || st.Size() != int64(len(data)) ||
		after.Size() != st.Size() || !st.ModTime().Equal(after.ModTime()) {
		clear(data)
		return nil, ErrDigest
	}
	return data, nil
}

// Only a database and its private rollback journal belong to this vault.
// A WAL or a second database is not silently accepted.
func inventory(dir string, writing bool) (os.FileInfo, error) {
	if !checkedDir(dir) {
		return nil, ErrPrivate
	}
	folder, err := os.Open(dir)
	if err != nil {
		return nil, ErrPrivate
	}
	names, err := folder.Readdirnames(3)
	folder.Close()
	if err != nil || len(names) < 1 || len(names) > 2 {
		return nil, ErrPrivate
	}
	var main os.FileInfo
	for _, name := range names {
		if name != FileName && name != FileName+"-journal" {
			return nil, ErrPrivate
		}
		path := filepath.Join(dir, name)
		if writing && name == FileName+"-journal" {
			// SQLite may keep the journal open without sharing on Windows.
			if _, err := privatefile.StatRegular(path); err != nil {
				return nil, ErrPrivate
			}
			continue
		}
		f, err := storage.OpenPrivate(path)
		if err != nil {
			return nil, ErrPrivate
		}
		st, err := f.Stat()
		f.Close()
		if err != nil || st.Size() > maxDB {
			return nil, ErrPrivate
		}
		if name == FileName {
			main = st
		}
	}
	if main == nil {
		return nil, ErrPrivate
	}
	return main, nil
}

func (q Request) prepare(ctx context.Context) (keys, os.FileInfo, error) {
	if !checkedDir(filepath.Dir(q.Key)) {
		return keys{}, nil, ErrPrivate
	}
	if q.Action == "init" {
		if _, err := os.Lstat(q.Key); !errors.Is(err, os.ErrNotExist) {
			return keys{}, nil, ErrPrivate
		}
		if _, err := os.Lstat(q.Directory); !errors.Is(err, os.ErrNotExist) {
			return keys{}, nil, ErrPrivate
		}
		raw, err := generateKey()
		if err != nil {
			return keys{}, nil, err
		}
		defer clear(raw)
		if ctx.Err() != nil {
			return keys{}, nil, ctx.Err()
		}
		if privatefile.Mkdir(q.Directory) != nil || !checkedDir(q.Directory) ||
			privatefile.WriteExclusive(q.Key, raw) != nil {
			return keys{}, nil, ErrPrivate
		}
		f, err := privatefile.CreateExclusive(filepath.Join(q.Directory, FileName))
		if err != nil || f.Close() != nil {
			return keys{}, nil, ErrPrivate
		}
	}
	raw, err := readBounded(q.Key, 1024)
	if err != nil {
		return keys{}, nil, ErrPrivate
	}
	defer clear(raw)
	k, err := parseKey(raw)
	if err != nil {
		return keys{}, nil, err
	}
	st, err := inventory(q.Directory, false)
	if err != nil || q.Action != "init" && st.Size() == 0 {
		return keys{}, nil, ErrPrivate
	}
	return k, st, nil
}

func (q Request) record(k keys, l *ledger, now time.Time) (receipt, string, error) {
	r := l.next(q.Action, now)
	r.ID, r.Review, r.Custodian = q.ID, q.Review, q.Custodian
	switch q.Action {
	case "init":
		r.CapacityMiB, r.Retention, r.KeyPin = q.CapacityMiB, q.RetentionDays, k.fingerprint
	case "analysis":
		raw, err := readBounded(q.Input, 4096)
		if err != nil {
			return receipt{}, "", err
		}
		defer clear(raw)
		report, err := casework.ParseAnalysis(raw)
		if err != nil || digest(raw) != q.SHA256 {
			return receipt{}, "", ErrDigest
		}
		r.Analysis = &Analysis{Report: report, SHA256: q.SHA256}
	case "import":
		data, err := readBounded(q.Input, MaxFile)
		if err != nil {
			return receipt{}, "", err
		}
		defer clear(data)
		if digest(data) != q.SHA256 {
			return receipt{}, "", ErrDigest
		}
		r.Bytes = int64(len(data))
		if l.used+r.Bytes > l.capacity {
			return receipt{}, "", ErrCapacity
		}
		r.ID, r.EventID, r.SHA256, r.Shape = uuid.NewString(), q.EventID, q.SHA256, shape(data)
		sealed, err := k.body.Encrypt(data)
		if err != nil || len(sealed) > maxCipher {
			return receipt{}, "", ErrUnavailable
		}
		r.Cipher = digest([]byte(sealed))
		return r, sealed, nil
	}
	return r, "", nil
}

// Run never returns a report on a failed transaction. In particular, a
// failed write must not publish a prospective head.
func Run(ctx context.Context, q Request) (Report, error) {
	return run(ctx, q, time.Now)
}

func run(ctx context.Context, q Request, clock func() time.Time) (Report, error) {
	if err := q.validate(); err != nil {
		return Report{}, err
	}
	if ctx.Err() != nil {
		return Report{}, ctx.Err()
	}
	k, initial, err := q.prepare(ctx)
	if err != nil {
		return Report{}, err
	}
	db, err := open(filepath.Join(q.Directory, FileName), q.readonly())
	if err != nil {
		return Report{}, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Report{}, ErrUnavailable
	}
	defer tx.Rollback()
	if err = checkSchema(ctx, tx, q.Action == "init"); err != nil {
		return Report{}, err
	}
	now := clock().UTC()
	if now.Year() < 1970 || now.Year() > 9998 {
		return Report{}, ErrTime
	}
	l := newLedger(k.vault)
	if q.Action != "init" {
		l, err = load(ctx, tx, k, now)
		if err != nil {
			return Report{}, err
		}
		if q.Head != "" && l.head != q.Head {
			return Report{}, ErrChanged
		}
		if err = checkBodies(ctx, tx, k, l); err != nil {
			return Report{}, err
		}
	}
	if !q.readonly() {
		if q.Action == "expire" {
			item := l.items[q.ID]
			if item == nil || item.SHA256 != q.SHA256 {
				return Report{}, ErrState
			}
		}
		r, body, err := q.record(k, l, now)
		if err != nil {
			return Report{}, err
		}
		if err = save(ctx, tx, k, l, r, body); err != nil {
			return Report{}, err
		}
		q.ID = r.ID
	}
	report, err := l.report(q, now)
	if err != nil {
		return Report{}, err
	}
	current, err := inventory(q.Directory, !q.readonly())
	if err != nil || !os.SameFile(initial, current) {
		return Report{}, ErrPrivate
	}
	key, err := readBounded(q.Key, 1024)
	defer clear(key)
	if err != nil || digest(key) != k.fingerprint {
		return Report{}, ErrInvalid
	}
	if ctx.Err() != nil {
		return Report{}, ctx.Err()
	}
	if tx.Commit() != nil {
		return Report{}, ErrUnavailable
	}
	return report, nil
}
