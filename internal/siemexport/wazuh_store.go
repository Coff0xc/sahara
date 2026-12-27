package siemexport

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
)

const (
	wazuhDB     = "wazuh-local.db"
	wazuhSchema = `
CREATE TABLE binding(id INTEGER PRIMARY KEY CHECK(id=1), source TEXT NOT NULL, seed TEXT NOT NULL,
 prior_events INTEGER NOT NULL, prior_page INTEGER NOT NULL, prior_pos INTEGER NOT NULL, prior_chain TEXT NOT NULL) STRICT;
CREATE TABLE files(id INTEGER PRIMARY KEY, entries INTEGER NOT NULL, size INTEGER NOT NULL, digest TEXT NOT NULL,
 page INTEGER NOT NULL, pos INTEGER NOT NULL, chain TEXT NOT NULL, pending INTEGER NOT NULL CHECK(pending IN(0,1))) STRICT;
CREATE UNIQUE INDEX single_intent ON files(pending) WHERE pending=1;
PRAGMA user_version=1;`
)

type wazuhStore struct {
	db       *sql.DB
	info     os.FileInfo
	dir, key string
	prior    wazuhPrior
}

type wazuhPrior struct {
	wazuhPosition
	Events int64
	seed   string
}

// The old directory is checked read-only. Operators must stop its producer
// before switching collectors. Stable references also survive this handover.
func previousWazuh(ctx context.Context, c WazuhConfig, bind string) (*wazuhPrior, error) {
	prev, err := filepath.Abs(c.Previous)
	if err != nil {
		return nil, errWazuh
	}
	a, b := strings.ToLower(prev)+string(os.PathSeparator), strings.ToLower(c.Output)+string(os.PathSeparator)
	if strings.HasPrefix(a, b) || strings.HasPrefix(b, a) {
		return nil, errWazuh
	}
	c.Output, c.Previous = prev, ""
	status, err := Wazuh(ctx, c, true)
	if err != nil || status.Pending || status.Files == 0 {
		return nil, errWazuh
	}
	s, files, err := openWazuh(ctx, c, bind, true, nil)
	if err != nil {
		return nil, errWazuh
	}
	defer s.db.Close()
	if len(files) != status.Files {
		return nil, errWazuh
	}
	last := files[len(files)-1]
	if last.Pending || last.Page != status.LastPage || last.Pos != status.LastPosition {
		return nil, errWazuh
	}
	return &wazuhPrior{wazuhPosition: last.wazuhPosition, Events: status.PriorEvents + status.Events, seed: s.key}, nil
}

func (s *wazuhStore) available() bool {
	fi, err := privatefile.StatRegular(filepath.Join(s.dir, wazuhDB))
	return err == nil && os.SameFile(fi, s.info) && privatefile.CheckDirectory(s.dir) == nil
}

func openWazuh(ctx context.Context, c WazuhConfig, bind string, ro bool, prior *wazuhPrior) (*wazuhStore, []wazuhFile, error) {
	path := filepath.Join(c.Output, wazuhDB)
	if _, err := privatefile.StatRegular(path + "-journal"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, nil, errWazuh
	}
	if _, err := privatefile.StatRegular(path); err != nil {
		items, readErr := os.ReadDir(c.Output)
		if ro || !errors.Is(err, os.ErrNotExist) || readErr != nil || len(items) != 0 || privatefile.WriteExclusive(path, nil) != nil {
			return nil, nil, errWazuh
		}
	}
	files, err := os.ReadDir(c.Output)
	if err != nil || len(files) > 203 {
		return nil, nil, errWazuh
	}
	onlyDB := true
	for _, file := range files {
		if _, err := privatefile.StatRegular(filepath.Join(c.Output, file.Name())); err != nil {
			return nil, nil, errWazuh
		}
		if file.Name() != wazuhDB && file.Name() != wazuhDB+"-journal" {
			onlyDB = false
		}
	}
	fi, err := privatefile.StatRegular(path)
	if err != nil {
		return nil, nil, errWazuh
	}
	q := url.Values{"mode": {"rw"}, "_txlock": {"immediate"}, "_pragma": {"busy_timeout(1500)", "trusted_schema(OFF)", "synchronous(FULL)", "secure_delete(ON)"}}
	if ro {
		q.Set("mode", "ro")
		q.Del("_txlock")
	}
	dsn, err := sqliteutil.DSN(path, q)
	if err != nil {
		return nil, nil, errWazuh
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, nil, errWazuh
	}
	db.SetMaxOpenConns(1)
	s := &wazuhStore{db: db, dir: c.Output, info: fi}
	entries, err := s.inspect(ctx, bind, onlyDB && !ro && fi.Size() == 0, prior)
	if err != nil {
		_ = db.Close()
		return nil, nil, errWazuh
	}
	return s, entries, nil
}

func (s *wazuhStore) inspect(ctx context.Context, bind string, create bool, prior *wazuhPrior) ([]wazuhFile, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, errWazuh
	}
	defer tx.Rollback()
	var version int
	if !s.available() || tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version) != nil {
		return nil, errWazuh
	}
	if version == 0 && create {
		if _, err := tx.ExecContext(ctx, wazuhSchema); err != nil {
			return nil, errWazuh
		}
		if prior == nil {
			prior = &wazuhPrior{seed: rand.Text() + rand.Text()}
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO binding VALUES(1,?,?,?,?,?,?)", bind, prior.seed, prior.Events, prior.Page, prior.Pos, prior.Chain); err != nil {
			return nil, errWazuh
		}
	} else if version != 1 {
		return nil, errWazuh
	}
	var check, source string
	if tx.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&check) != nil || check != "ok" ||
		tx.QueryRowContext(ctx, "SELECT source,seed,prior_events,prior_page,prior_pos,prior_chain FROM binding WHERE id=1").Scan(&source, &s.key, &s.prior.Events, &s.prior.Page, &s.prior.Pos, &s.prior.Chain) != nil ||
		source != bind || len(s.key) < 32 || len(s.key) > 128 {
		return nil, errWazuh
	}
	s.prior.seed = s.key
	if prior != nil && s.prior != *prior || s.prior.Events < 0 ||
		s.prior.Events == 0 && s.prior.wazuhPosition != (wazuhPosition{}) ||
		s.prior.Events > 0 && (s.prior.Page < 1 || s.prior.Pos < 1 || s.prior.Pos > 500 || !digestPattern.MatchString(s.prior.Chain)) {
		return nil, errWazuh
	}
	rows, err := tx.QueryContext(ctx, "SELECT id,entries,size,digest,page,pos,chain,pending FROM files ORDER BY id")
	if err != nil {
		return nil, errWazuh
	}
	defer rows.Close()
	allowed := map[string]bool{wazuhDB: true, wazuhDB + "-journal": true}
	var files []wazuhFile
	pending := false
	for rows.Next() {
		var f wazuhFile
		if pending || rows.Scan(&f.Index, &f.Rows, &f.Size, &f.Digest, &f.Page, &f.Pos, &f.Chain, &f.Pending) != nil ||
			f.Index != len(files)+1 || f.Index > 200 || f.Rows < 1 || int64(f.Rows) > f.Size || f.Size > maxSegmentBytes || f.Page < 1 || f.Pos < 1 || f.Pos > 500 ||
			!digestPattern.MatchString(f.Digest) || !digestPattern.MatchString(f.Chain) {
			return nil, errWazuh
		}
		allowed[f.name()] = true
		pending = f.Pending
		if pending {
			allowed[".stage-"+f.Digest] = true
		}
		files = append(files, f)
	}
	if rows.Err() != nil {
		return nil, errWazuh
	}
	items, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, errWazuh
	}
	for _, item := range items {
		if !allowed[item.Name()] {
			return nil, errWazuh
		}
	}
	if tx.Commit() != nil {
		return nil, errWazuh
	}
	return files, nil
}

func (s *wazuhStore) verifyFile(f wazuhFile) error {
	if !s.available() {
		return errWazuh
	}
	path := filepath.Join(s.dir, f.name())
	if _, err := os.Lstat(path); f.Pending && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	b, err := readPrivate(path, f.Size)
	if err != nil || int64(len(b)) != f.Size || digest(b) != f.Digest {
		return errWazuh
	}
	return nil
}

// The durable intent only stores a digest and the verified source position.
// Recovery rebuilds the same bytes from the original, bound ECS directory.
func (s *wazuhStore) reserve(ctx context.Context, f wazuhFile) error {
	if !s.available() {
		return errWazuh
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO files SELECT ?,?,?,?,?,?,?,1
 WHERE NOT EXISTS(SELECT 1 FROM files WHERE pending=1) AND
 (SELECT COALESCE(MAX(id),0)+1 FROM files)=?`, f.Index, f.Rows, f.Size, f.Digest, f.Page, f.Pos, f.Chain, f.Index)
	if err != nil {
		return errWazuh
	}
	n, err := res.RowsAffected()
	if err != nil || n != 1 {
		return errWazuh
	}
	return nil
}

func (s *wazuhStore) checkStage(f wazuhFile, body []byte, retire bool) error {
	stage := filepath.Join(s.dir, ".stage-"+f.Digest)
	if _, err := os.Lstat(stage); err == nil {
		partial, e := readPrivate(stage, f.Size)
		if e != nil || !bytes.HasPrefix(body, partial) || retire && os.Remove(stage) != nil {
			return errWazuh
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return errWazuh
	}
	return nil
}

func (s *wazuhStore) publish(ctx context.Context, f wazuhFile, body []byte) error {
	if !s.available() || digest(body) != f.Digest || !digestPattern.MatchString(f.Digest) || int64(len(body)) != f.Size {
		return errWazuh
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return errWazuh
	}
	defer tx.Rollback()
	var pending bool
	if tx.QueryRowContext(ctx, "SELECT pending FROM files WHERE id=? AND digest=? AND chain=?", f.Index, f.Digest, f.Chain).Scan(&pending) != nil || !pending {
		return errWazuh
	}
	target := filepath.Join(s.dir, f.name())
	stage := filepath.Join(s.dir, ".stage-"+f.Digest)
	// Only a private, matching prefix left by this exact intent can be
	// retired. Never delete, append to, or overwrite a visible JSONL file.
	if err := s.checkStage(f, body, true); err != nil {
		return err
	}
	if _, err := os.Lstat(target); errors.Is(err, os.ErrNotExist) {
		if privatefile.WriteExclusive(stage, body) != nil {
			return errWazuh
		}
		if privatefile.Publish(stage, target) != nil || os.Remove(stage) != nil {
			return errWazuh
		}
	}
	f.Pending = false
	if err := s.verifyFile(f); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE files SET pending=0 WHERE id=?", f.Index); err != nil || tx.Commit() != nil {
		return errWazuh
	}
	return nil
}
