package siemexport

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math/bits"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type Config struct {
	URL, TokenFile, Directory, Format string
	AcceptStream, AcceptGap           string
	Limit, Rate, Retries, MaxPages    int
	MaxBytes                          int64
	Follow                            bool
	Interval                          time.Duration
}

type Gap struct {
	Stream      string  `json:"stream_id"`
	After       int64   `json:"after"`
	Through     int64   `json:"through"`
	Unavailable int64   `json:"unavailable_sequences"`
	Ranges      []Range `json:"ranges"`
	AcceptedAt  string  `json:"accepted_at,omitempty"`
}

type Report struct {
	State          string `json:"state"`
	Format         string `json:"format,omitempty"`
	Origin         string `json:"origin_sha256,omitempty"`
	Stream         string `json:"stream_id,omitempty"`
	Cursor         int64  `json:"cursor"`
	Watermark      int64  `json:"high_watermark"`
	Pages          int64  `json:"committed_pages"`
	Segments       int64  `json:"local_segments"`
	Bytes          int64  `json:"local_bytes"`
	Events         int64  `json:"local_events"`
	Duplicates     int64  `json:"duplicates"`
	Missing        int64  `json:"unavailable_sequences"`
	StreamChanges  int64  `json:"stream_changes"`
	Pending        bool   `json:"pending_publication"`
	LastGap        *Gap   `json:"last_accepted_gap,omitempty"`
	ProposedStream string `json:"proposed_stream_id,omitempty"`
	ProposedGap    *Gap   `json:"proposed_gap,omitempty"`
	GapApproval    string `json:"gap_approval,omitempty"`
	Requests       int    `json:"requests_this_run"`
	Retries        int    `json:"retries_this_run"`
}

func validFormat(f string) bool { return f == "ecs" || f == "elastic" || f == "splunk" }

func (r *Report) advance(stream string, cursor, watermark int64) {
	if r.Stream != "" && r.Stream != stream {
		r.StreamChanges++
	}
	r.Stream, r.Cursor, r.Watermark = stream, cursor, watermark
	r.Pages++
}

// Add the SHA-256 of each identity modulo 2^256. Besides matching the exact
// indexed membership of each page, compare the complete multisets. This
// detects an identity repeated in different pages even when the total and
// the members checked in each page look correct. Memory is independent of
// the number of events and no additional identity index is persisted.
type identitySum [4]uint64

func (s *identitySum) add(id string) {
	hash := sha256.Sum256([]byte(id))
	var carry uint64
	for i := range s {
		s[i], carry = bits.Add64(s[i], binary.LittleEndian.Uint64(hash[i*8:]), carry)
	}
}

func (s *identitySum) verifyPage(ctx context.Context, tx *sql.Tx, format string, page, added int64, raw []byte) error {
	jobs, err := decodeSegment(format, page, int(added), raw)
	if err != nil {
		return errLocal
	}
	ids := make([]any, len(jobs))
	for i, job := range jobs {
		ids[i] = job.id
		s.add(job.id)
	}
	var indexed int
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	if err := tx.QueryRowContext(ctx, "SELECT count(DISTINCT event_id) FROM seen WHERE event_id IN ("+placeholders+")", ids...).Scan(&indexed); err != nil || indexed != len(ids) {
		return errLocal
	}
	return nil
}

func (s identitySum) verifyIndex(ctx context.Context, tx *sql.Tx, total int64) error {
	rows, err := tx.QueryContext(ctx, "SELECT event_id FROM seen WHERE length(event_id) BETWEEN 1 AND 128")
	if err != nil {
		return errLocal
	}
	defer rows.Close()
	var count int64
	var indexed identitySum
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return errLocal
		}
		indexed.add(id)
		count++
	}
	if rows.Err() != nil || count != total || indexed != s {
		return errLocal
	}
	return nil
}

// Verify all published segments and cursor transitions before continuing.
// Status also works offline and never finalizes a pending write.
func (l *ledger) inspect(ctx context.Context, verify bool, r *Report) error {
	if !l.available() {
		return errLocal
	}
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return errLocal
	}
	defer tx.Rollback()
	var total int64
	if tx.QueryRowContext(ctx, "SELECT origin,format FROM destination WHERE id=1").Scan(&r.Origin, &r.Format) != nil ||
		tx.QueryRowContext(ctx, "SELECT count(*) FROM seen").Scan(&total) != nil ||
		!digestPattern.MatchString(r.Origin) || !validFormat(r.Format) {
		return errLocal
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,stream,start,cursor,watermark,added,duplicates,missing,size,digest,gaps,accepted_at,pending IS NOT NULL FROM pages ORDER BY id`)
	if err != nil {
		return errLocal
	}
	defer rows.Close()
	var pendingFile string
	var seen int64
	var identities identitySum
	for rows.Next() {
		var n, watermark, added, duplicates, size int64
		var gap Gap
		var checksum, ranges string
		var pending bool
		if rows.Scan(&n, &gap.Stream, &gap.After, &gap.Through, &watermark, &added, &duplicates, &gap.Unavailable, &size, &checksum, &ranges, &gap.AcceptedAt, &pending) != nil ||
			r.Pending || n != r.Pages+1 || !validStream(gap.Stream) || gap.After < 0 || gap.Through < gap.After || watermark < gap.Through ||
			r.Stream == gap.Stream && (gap.After != r.Cursor || watermark < r.Watermark) || r.Stream != gap.Stream && gap.After != 0 ||
			gap.Unavailable < 0 || added < 0 || duplicates < 0 || added+duplicates > 500 || gap.Through-gap.After-gap.Unavailable != added+duplicates ||
			size < 0 || size > maxSegmentBytes || (added > 0) != (size > 0) {
			return errLocal
		}
		if _, err := time.Parse(time.RFC3339Nano, gap.AcceptedAt); err != nil || !digestPattern.MatchString(checksum) {
			return errLocal
		}
		seen += added
		if pending {
			if verify {
				var payload []byte
				if size <= 0 || tx.QueryRowContext(ctx, "SELECT pending FROM pages WHERE id=? AND length(pending)=?", n, size).Scan(&payload) != nil || digest(payload) != checksum ||
					identities.verifyPage(ctx, tx, r.Format, n, added, payload) != nil {
					return errLocal
				}
			}
			r.Pending = true
			pendingFile = segmentName(n)
			continue
		}
		if size > 0 {
			if verify {
				raw, err := readPrivate(filepath.Join(l.dir, segmentName(n)), size)
				if err != nil || int64(len(raw)) != size || digest(raw) != checksum || identities.verifyPage(ctx, tx, r.Format, n, added, raw) != nil {
					return errLocal
				}
			}
			r.Segments++
			r.Bytes += size
		}
		r.advance(gap.Stream, gap.Through, watermark)
		r.Events += added
		r.Duplicates += duplicates
		r.Missing += gap.Unavailable
		if gap.Unavailable > 0 {
			if json.Unmarshal([]byte(ranges), &gap.Ranges) != nil {
				return errLocal
			}
			r.LastGap = &gap
		}
	}
	if rows.Err() != nil || total != seen {
		return errLocal
	}
	if verify {
		if rows.Close() != nil || identities.verifyIndex(ctx, tx, total) != nil {
			return errLocal
		}
		files, err := os.ReadDir(l.dir)
		if err != nil {
			return errLocal
		}
		var count int64
		for _, file := range files {
			name := file.Name()
			switch {
			case name == ledgerName || name == ledgerName+"-journal" || name == pendingFile ||
				strings.HasPrefix(name, ".stage-") && validStream(strings.TrimPrefix(name, ".stage-")):
			case strings.HasSuffix(name, ".ndjson"):
				count++
			default:
				return errLocal
			}
		}
		if count != r.Segments {
			return errLocal
		}
	}
	return nil
}

func Status(ctx context.Context, dir string) (Report, error) {
	r := Report{State: "error"}
	l, err := openLedger(ctx, dir, "", "", true)
	if err != nil {
		return r, err
	}
	defer l.db.Close()
	if err := l.inspect(ctx, true, &r); err != nil {
		return Report{State: "error"}, err
	}
	r.State = "verified_local"
	if r.Pending {
		r.State = "pending"
	}
	return r, nil
}

func Pull(ctx context.Context, c Config) (Report, error) {
	r := Report{State: "error"}
	if c.Directory == "" || c.Limit < 1 || c.Limit > 500 || c.MaxPages < 1 || c.MaxPages > 100000 ||
		c.Retries < 0 || c.Retries > 8 || c.Rate < 1 || c.Rate > 120 || c.Interval < time.Second || c.Interval > time.Hour ||
		c.MaxBytes < 1 || !validFormat(c.Format) || c.AcceptStream != "" && !validStream(c.AcceptStream) ||
		c.AcceptGap != "" && !digestPattern.MatchString(c.AcceptGap) {
		return r, errors.New("invalid SIEM options")
	}
	base, err := origin(c.URL)
	if err != nil {
		return r, err
	}
	c.URL = base
	if _, err := readToken(c.TokenFile); err != nil {
		return r, err
	}
	l, err := openLedger(ctx, c.Directory, digest([]byte(base)), c.Format, false)
	if err != nil {
		return r, err
	}
	defer l.db.Close()
	if err := l.inspect(ctx, true, &r); err != nil {
		return Report{State: "error"}, err
	}
	if r.Pending {
		if err := l.publish(ctx); err != nil {
			return r, err
		}
		r = Report{State: "error"}
		if err := l.inspect(ctx, false, &r); err != nil {
			return Report{State: "error"}, err
		}
	}
	f := feed{cfg: c, client: client(), report: &r}
	defer f.client.CloseIdleConnections()
	err = f.collect(ctx, l)
	if errors.Is(ctx.Err(), context.Canceled) && (errors.Is(err, context.Canceled) || errors.Is(err, errLocal)) {
		r.State = "stopped"
		err = nil
	}
	// One final read also covers an interrupted local publication. No network
	// call is made after cancellation.
	end, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	summary := Report{State: r.State, Requests: r.Requests, Retries: r.Retries, ProposedStream: r.ProposedStream, ProposedGap: r.ProposedGap, GapApproval: r.GapApproval}
	if check := l.inspect(end, false, &summary); check != nil {
		return Report{State: "error"}, check
	}
	return summary, err
}

func (f *feed) collect(ctx context.Context, l *ledger) error {
	r, c := f.report, f.cfg
	for i := 0; c.Follow || i < c.MaxPages; i++ {
		after := r.Cursor
		page, err := f.fetch(ctx, r.Stream, after)
		if errors.Is(err, errCursor) && r.Stream != "" {
			page, err = f.fetch(ctx, "", 0)
			if err != nil {
				return err
			}
			if page.StreamID == r.Stream {
				return errCursor
			}
			if c.AcceptStream != page.StreamID {
				r.ProposedStream = page.StreamID
				r.State = "stream_change"
				return errors.New("review proposed_stream_id before --accept-stream")
			}
			c.AcceptStream = ""
			after = 0
		}
		if err != nil {
			return err
		}
		if page.StreamID == r.Stream && page.HighWatermark < r.Watermark {
			return errCursor
		}
		if page.Missing > 0 {
			gap := Gap{Stream: page.StreamID, After: after, Through: page.NextCursor, Unavailable: page.Missing, Ranges: gaps(page, after)}
			raw, _ := json.Marshal(gap)
			approval := digest(append([]byte(r.Origin), raw...))
			if approval != c.AcceptGap {
				r.State = "gap"
				if page.StreamID != r.Stream && r.Stream != "" {
					r.ProposedStream = page.StreamID
				}
				r.ProposedGap, r.GapApproval = &gap, approval
				return errors.New("review proposed_gap before --accept-gap")
			}
			c.AcceptGap = ""
		}
		if page.StreamID != r.Stream || page.NextCursor != after {
			if err := l.stage(ctx, r.Pages, after, page, c.Format, c.MaxBytes); err != nil {
				return err
			}
			if err := l.publish(ctx); err != nil {
				return err
			}
			r.advance(page.StreamID, page.NextCursor, page.HighWatermark)
		}
		if !page.HasMore {
			if !c.Follow {
				r.State = "caught_up"
				return nil
			}
			if err := wait(ctx, c.Interval); err != nil {
				return err
			}
		}
	}
	r.State = "page_limit"
	return nil
}
