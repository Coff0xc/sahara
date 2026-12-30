package analytics

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/siem"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/google/uuid"
)

type span struct {
	From    int64 `json:"from"`
	Through int64 `json:"through"`
}

// page mirrors a committed v1 ledger row, not an arbitrary NDJSON file.
// Event text, stream UUIDs, acceptance times and source paths stay local to
// the import operation. Prefixes include even empty pages and approved gaps.
type page struct {
	Number                           int64
	Stream                           string
	After, Cursor, Watermark         int64
	Added, Duplicates, Missing, Size int64
	Digest                           string
	Gaps                             []span
	Accepted                         string
	changed                          bool // derived from the previous committed row, excluded from the commitment
}

func (p page) valid(prev page) bool {
	id, err := uuid.Parse(p.Stream)
	at, errAt := time.Parse(time.RFC3339Nano, p.Accepted)
	if p.Number != prev.Number+1 || err != nil || id == uuid.Nil || id.String() != p.Stream ||
		errAt != nil || at.UTC().Format(time.RFC3339Nano) != p.Accepted ||
		p.After < 0 || p.Cursor < p.After || p.Watermark < p.Cursor ||
		p.Stream == prev.Stream && (p.After != prev.Cursor || p.Watermark < prev.Watermark || p.Cursor == p.After) ||
		p.Stream != prev.Stream && p.After != 0 ||
		p.Added < 0 || p.Added > 500 || p.Duplicates < 0 || p.Duplicates > 500-p.Added ||
		p.Missing < 0 || p.Cursor-p.After-p.Missing != p.Added+p.Duplicates ||
		p.Size < 0 || p.Size > 8<<20 || (p.Added > 0) != (p.Size > 0) || !digestRE.MatchString(p.Digest) ||
		p.Size == 0 && p.Digest != hash(nil) || p.Gaps == nil || len(p.Gaps) > 501 {
		return false
	}
	last, missing := p.After, int64(0)
	for i, g := range p.Gaps {
		if g.From <= last || i > 0 && g.From-last <= 1 || g.Through < g.From || g.Through > p.Cursor {
			return false
		}
		missing += g.Through - g.From + 1
		last = g.Through
	}
	return missing == p.Missing
}

func (h *Head) advance(p page, changed bool) error {
	if h.Pages+1 != p.Number || math.MaxInt64-h.Missing < p.Missing {
		return ErrSource
	}
	h.Prefix = commitment("source-page", struct {
		Previous string
		Page     page
	}{h.Prefix, p})
	h.Pages = p.Number
	h.Cursor = p.Cursor
	h.Watermark = p.Watermark
	h.Events += p.Added
	h.Duplicates += p.Duplicates
	h.Missing += p.Missing
	if changed {
		h.StreamChanges++
	}
	return nil
}

type item struct {
	month    int
	hour     int64
	protocol string
	ref      [32]byte
	values   Counts
}

func narrow(e siem.Event, origin string) item {
	t := e.Timestamp.UTC()
	i := item{month: monthKey(t), hour: t.Unix() / 3600, protocol: e.Network.Protocol,
		ref: sha256.Sum256([]byte("sahara-analytics-v1:event\n" + origin + "\n" + e.Event.ID))}
	i.values = eventCounts(e)
	return i
}

func eventCounts(e siem.Event) Counts {
	var c Counts
	if e.Sahara.Source == "ssh_lifecycle" {
		c.Closures = 1
	} else {
		c.Interactions = 1
	}
	if risk := e.Sahara.Risk; risk != nil {
		switch risk.Level {
		case "low":
			c.Low = 1
		case "medium":
			c.Medium = 1
		case "high":
			c.High = 1
		}
		if risk.Outcome == "rejected_unchanged" {
			c.Denied = 1
		}
	}
	if len(e.Sahara.EvidenceGaps) > 0 {
		c.Gaps = 1
	}
	if slices.Contains(e.Sahara.EvidenceGaps, "capture_unavailable") {
		c.NoCapture = 1
	}
	return c
}

func segmentUnchanged(path string, opened *os.File, before os.FileInfo) bool {
	end, err := opened.Stat()
	if err != nil || !os.SameFile(before, end) || end.Size() != before.Size() || !before.ModTime().Equal(end.ModTime()) {
		return false
	}
	// Unlike SQLite handles, segment files have no process-wide database
	// locks. Reopening checks privacy and link count even if the file's
	// length, modification time and identity have remained the same.
	current, err := storage.OpenPrivate(path)
	if err != nil {
		return false
	}
	info, err := current.Stat()
	return current.Close() == nil && err == nil && os.SameFile(before, info) && before.Size() == info.Size() && before.ModTime().Equal(info.ModTime())
}

// Keep at most one page of already reduced items. The source exporter writes
// json.Encoder output, one newline-terminated event per record; exact round
// trips reject duplicate names, other payloads and newly introduced fields.
func readSegment(ctx context.Context, sourceLedger *sql.Tx, source, origin string, p page) ([]item, error) {
	path := filepath.Join(source, fmt.Sprintf("part-%016d.ndjson", p.Number))
	if p.Size == 0 {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return nil, ErrSource
		}
		return nil, nil
	}
	f, err := storage.OpenPrivate(path)
	if err != nil {
		return nil, ErrSource
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() != p.Size {
		return nil, ErrSource
	}
	sum := sha256.New()
	reader := bufio.NewReaderSize(io.TeeReader(io.LimitReader(f, p.Size+1), sum), 64<<10)
	items := make([]item, 0, p.Added)
	ids := make([]any, 0, p.Added)
	seen := make(map[[32]byte]bool)
	last, rangeIndex := p.After, 0
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		line, err := reader.ReadSlice('\n')
		if errors.Is(err, io.EOF) && len(line) == 0 {
			break
		}
		if err != nil || int64(len(items)) >= p.Added {
			return nil, ErrSource
		}
		var e siem.Event
		if json.Unmarshal(line, &e) != nil || !siem.ValidExternal(e) || e.Timestamp.Location() != time.UTC ||
			e.Timestamp.Year() < 1970 || e.Timestamp.Year() > 2099 || e.Event.Sequence <= last || e.Event.Sequence > p.Cursor {
			return nil, ErrSource
		}
		encoded, err := json.Marshal(e)
		if err != nil || !bytes.Equal(encoded, line[:len(line)-1]) {
			return nil, ErrSource
		}
		last = e.Event.Sequence
		for rangeIndex < len(p.Gaps) && p.Gaps[rangeIndex].Through < last {
			rangeIndex++
		}
		if rangeIndex < len(p.Gaps) && p.Gaps[rangeIndex].From <= last {
			return nil, ErrSource
		}
		value := narrow(e, origin)
		if seen[value.ref] {
			return nil, ErrConflict
		}
		seen[value.ref] = true
		items = append(items, value)
		ids = append(ids, e.Event.ID)
	}
	if int64(len(items)) != p.Added || hex.EncodeToString(sum.Sum(nil)) != p.Digest || !segmentUnchanged(path, f, info) {
		return nil, ErrSource
	}
	// The committed page and the source's durable identity index must name
	// the same events. A matching index count does not detect substituted
	// IDs. Use the read snapshot which supplied the page metadata and check
	// only this bounded page (at most 500 identifiers).
	var indexed int
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	if err := sourceLedger.QueryRowContext(ctx, "SELECT count(DISTINCT event_id) FROM seen WHERE event_id IN ("+placeholders+")", ids...).Scan(&indexed); err != nil || indexed != len(ids) {
		return nil, ErrSource
	}
	return items, nil
}

func bounds(ctx context.Context, tx *sql.Tx) (string, int64, error) {
	var origin, format string
	var schema, required, entries int
	var pages, first, count, added, fingerprints int64
	if tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&schema) != nil || schema != 1 ||
		tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type='table'
		AND name IN ('destination','seen','pages') AND sql LIKE 'CREATE TABLE %'`).Scan(&required) != nil || required != 3 ||
		tx.QueryRowContext(ctx, "SELECT count(*) FROM destination").Scan(&entries) != nil || entries != 1 ||
		tx.QueryRowContext(ctx, "SELECT origin,format FROM destination WHERE id=1 AND length(origin)=64 AND format='ecs'").Scan(&origin, &format) != nil ||
		!digestRE.MatchString(origin) || format != "ecs" ||
		tx.QueryRowContext(ctx, "SELECT coalesce(max(id),0) FROM pages").Scan(&pages) != nil ||
		tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pages WHERE pending IS NOT NULL)").Scan(&entries) != nil || entries != 0 {
		return "", 0, ErrSource
	}
	if pages < 0 || pages > maxPages {
		return "", 0, ErrBounds
	}
	// Validate the complete ledger's basic accounting before accepting even a
	// small new batch. Only the selected segment bodies are read below, but an
	// export with missing future pages or a drifted identity index is not a
	// consistent source for approval.
	if tx.QueryRowContext(ctx, `SELECT coalesce(min(id),0),count(*),coalesce(sum(added),0) FROM pages`).Scan(&first, &count, &added) != nil ||
		count != pages || pages > 0 && first != 1 || added < 0 || added > pages*500 ||
		tx.QueryRowContext(ctx, "SELECT count(*) FROM seen").Scan(&fingerprints) != nil || fingerprints != added {
		return "", 0, ErrSource
	}
	return origin, pages, nil
}

// Verify every prior ledger commitment, but only read the segment bodies
// selected by the operator. A later pull cannot silently replace a committed
// prefix. No unbounded directory listing, page blob or seen table is loaded.
func selected(ctx context.Context, tx *sql.Tx, c Batch, h Head, origin string, available int64) (Plan, []page, error) {
	var out Plan
	if h.Origin != origin || h.Pages > available {
		return out, nil, ErrConflict
	}
	from, to := c.From, c.Through
	upToDate := from == 0 && to == 0 && h.Pages == available
	if from == 0 {
		from = h.Pages + 1
	}
	if to == 0 {
		to = min(available, from+63)
	}
	if from < 1 || from > h.Pages+1 || to < from && !upToDate || to > available || to-from >= maxBatch {
		return out, nil, ErrBounds
	}
	out = Plan{State: "planned", Origin: origin, From: from, Through: to, Available: available, Floor: h.Floor, PreviousPages: h.Pages}
	end := max(to, h.Pages)
	rows, err := tx.QueryContext(ctx, `SELECT id,stream,start,cursor,watermark,added,duplicates,missing,size,digest,gaps,accepted_at
	 FROM pages WHERE id<=? AND length(stream)=36 AND length(digest)=64 AND length(gaps)<=32768 AND length(accepted_at)<=40
	 AND pending IS NULL ORDER BY id`, end)
	if err != nil {
		return Plan{}, nil, ErrSource
	}
	defer rows.Close()
	var prev page
	list := make([]page, 0, to-from+1)
	current := initial(origin)
	for rows.Next() {
		var p page
		var gaps []byte
		if rows.Scan(&p.Number, &p.Stream, &p.After, &p.Cursor, &p.Watermark, &p.Added, &p.Duplicates, &p.Missing, &p.Size,
			&p.Digest, &gaps, &p.Accepted) != nil || json.Unmarshal(gaps, &p.Gaps) != nil || !p.valid(prev) {
			return Plan{}, nil, ErrSource
		}
		raw, _ := json.Marshal(p.Gaps)
		if !bytes.Equal(raw, gaps) {
			return Plan{}, nil, ErrSource
		}
		change := prev.Number > 0 && p.Stream != prev.Stream
		if current.advance(p, change) != nil {
			return Plan{}, nil, ErrSource
		}
		if p.Number == h.Pages && (current.Prefix != h.Prefix || current.Cursor != h.Cursor || current.Watermark != h.Watermark ||
			current.Events != h.Events || current.Duplicates != h.Duplicates || current.Missing != h.Missing || current.StreamChanges != h.StreamChanges) {
			return Plan{}, nil, ErrConflict
		}
		if from <= p.Number && p.Number <= to {
			out.Events += p.Added
			out.Duplicates += p.Duplicates
			out.Missing += p.Missing
			out.Bytes += p.Size
			p.changed = change
			if change {
				out.StreamChanges++
			}
			if out.Bytes > maxInput {
				return Plan{}, nil, ErrBounds
			}
			if p.Number == to {
				out.Prefix = current.Prefix
				out.Cursor = p.Cursor
				out.Watermark = p.Watermark
			}
			list = append(list, p)
		}
		prev = p
	}
	if rows.Err() != nil || prev.Number != end || int64(len(list)) != to-from+1 {
		return Plan{}, nil, ErrSource
	}
	if upToDate {
		out.State = "no_new_export_pages"
		out.From = 0
		out.Cursor = h.Cursor
		out.Watermark = h.Watermark
		out.Prefix = h.Prefix
	}
	return out, list, nil
}
