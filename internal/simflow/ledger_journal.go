package simflow

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"slices"
	"sync"
	"time"
)

// An immutable prefix is identified by the digest of its exact stored
// blocks. A v1/v2 inline journal becomes a single block on its next write.
// Later operations append only new receipts. No read spans a callback.
type journalHead struct {
	Count int
	Bytes int
	Hash  [32]byte
}

func (h *journalHead) extend(raw []byte, count int) {
	sum := sha256.New()
	sum.Write(h.Hash[:])
	sum.Write(raw)
	sum.Sum(h.Hash[:0])
	h.Bytes += len(raw)
	h.Count += count
}

// Only ApplyBusiness uses the cache, and it always reads the authoritative
// header, expiry, version and clock. Check and legacy paths verify all blocks.
// A bounded, direct-mapped cache limits retention across active workspaces.
type journalCache struct {
	mu    sync.Mutex
	slots [8]journalSlot
}
type journalSlot struct {
	key      [32]byte
	version  int64
	checksum [32]byte
	head     journalHead
	w        businessWorkspace
	until    time.Time
}

func (c *journalCache) read(key [32]byte) journalSlot {
	c.mu.Lock()
	defer c.mu.Unlock()
	slot := c.slots[key[0]%8]
	if slot.key != key || time.Now().After(slot.until) {
		return journalSlot{}
	}
	return slot
}

func (c *journalCache) put(key [32]byte, version int64, checksum [32]byte, head journalHead, w businessWorkspace) {
	c.mu.Lock()
	defer c.mu.Unlock()
	slot := &c.slots[key[0]%8]
	if slot.key == key && slot.version > version && time.Now().Before(slot.until) {
		return
	}
	until := time.Now().Add(time.Minute)
	// Appending continuously must not indefinitely postpone a cold check.
	if slot.key == key && time.Now().Before(slot.until) {
		until = slot.until
	}
	*slot = journalSlot{key: key, version: version, checksum: checksum, head: head, w: w, until: until}
}

func (c *journalCache) invalidate(key [32]byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	slot := &c.slots[key[0]%8]
	if slot.key == key {
		*slot = journalSlot{}
	}
}

type journalWrite struct {
	data         []byte
	sum          [32]byte
	head         journalHead
	entries      []byte
	confirmation *BusinessConfirmation
}

func (l *Ledger) saveWorkspace(key [32]byte, version int64, s *session, confirmation *BusinessConfirmation, cached bool) error {
	w := journalWrite{head: s.journal, confirmation: confirmation}
	count := len(s.business.Receipts)
	if count < w.head.Count || count > 4096 {
		return ErrLedgerUnavailable
	}
	var err error
	if count > w.head.Count {
		w.entries, err = json.Marshal(s.business.Receipts[w.head.Count:])
		if err != nil {
			return ErrLedgerUnavailable
		}
		w.head.extend(w.entries, count-w.head.Count)
	}
	w.data, err = encodeSnapshot(s, businessWorkspace{Clocks: s.business.Clocks}, w.head)
	if err != nil || len(w.data)+w.head.Bytes > maxLedgerSnapshot {
		return ErrLedgerUnavailable
	}
	w.sum = sha256.Sum256(w.data)
	if l.postgres {
		err = l.savePostgres(key, version, w)
	} else {
		err = l.saveSQLite(key, version, w)
	}
	if err == nil && cached && count > 0 {
		l.cache.put(key, version+1, w.sum, w.head, s.business)
	}
	return err
}

// Invoked after the version and expiry checks and before the same commit.
func (l *Ledger) appendJournal(ctx context.Context, tx *sql.Tx, key [32]byte, w journalWrite) error {
	if len(w.entries) > 0 {
		if _, err := tx.ExecContext(ctx, `INSERT INTO business_journal_v1(digest,seq,entries) VALUES($1,$2,$3)`, key[:], w.head.Count, w.entries); err != nil {
			return ErrLedgerUnavailable
		}
	}
	return l.enqueue(ctx, tx, w.confirmation)
}

func (l *Ledger) restoreJournal(key [32]byte, version int64, checksum [32]byte, s *session, cached bool) error {
	target := s.journal
	if target.Count < 1 || target.Count > 4096 || target.Bytes < 1 || target.Bytes > maxLedgerSnapshot || len(s.business.Receipts) != 0 {
		return ErrLedgerUnavailable
	}
	var prefix journalSlot
	if cached {
		slot := l.cache.read(key)
		if slot.head == target && slot.version == version && slot.checksum == checksum {
			slot.w.Clocks = s.business.Clocks
			s.business = slot.w
			return nil
		}
		if slot.head.Count < target.Count && slot.version < version {
			prefix = slot
		}
	}
	err := l.readJournal(key, s, prefix)
	if err != nil && prefix.head.Count > 0 {
		// A replaced prefix must pass full validation against the same
		// authoritative head. Never use the old copy as a fallback.
		l.cache.invalidate(key)
		err = l.readJournal(key, s, journalSlot{})
	}
	if err != nil {
		return err
	}
	if cached {
		l.cache.put(key, version, checksum, target, s.business)
	}
	return nil
}

func (l *Ledger) readJournal(key [32]byte, s *session, prefix journalSlot) error {
	head, target := prefix.head, s.journal
	s.business.Receipts = slices.Clip(prefix.w.Receipts)
	// Rows are append-only for the lifetime of this code. The upper bound
	// ignores concurrent appends past the header we already authenticated.
	ctx, cancel := context.WithTimeout(context.Background(), pgLedgerTimeout)
	defer cancel()
	rows, err := l.db.QueryContext(ctx, `SELECT seq,entries FROM business_journal_v1
        WHERE digest=$1 AND seq>$2 AND seq<=$3 ORDER BY seq`, key[:], head.Count, target.Count)
	if err != nil {
		return ErrLedgerUnavailable
	}
	defer rows.Close()
	for rows.Next() {
		var seq int
		var block []byte
		var delta businessWorkspace
		if rows.Scan(&seq, &block) != nil || seq <= head.Count || head.Bytes+len(block) > target.Bytes ||
			json.Unmarshal(block, &delta.Receipts) != nil || len(delta.Receipts) != seq-head.Count {
			return ErrLedgerUnavailable
		}
		head.extend(block, len(delta.Receipts))
		s.business.Receipts = append(s.business.Receipts, delta.Receipts...)
	}
	if rows.Err() != nil || head != target || !s.business.RestoreTail(prefix.w) {
		return ErrLedgerUnavailable
	}
	return nil
}
