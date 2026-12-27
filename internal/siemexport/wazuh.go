package siemexport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/privacy"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/siem"
)

type WazuhConfig struct {
	Directory, Output, State            string
	Previous                            string
	RotateBytes, MaxBytes, MinFreeBytes int64
	MaxFiles                            int
}

type WazuhReport struct {
	State               string `json:"state"`
	Confirmation        string `json:"confirmation"`
	SourcePages         int64  `json:"source_pages"`
	SourceEvents        int64  `json:"source_events"`
	SourceMissing       int64  `json:"source_unavailable_sequences"`
	SourceDuplicates    int64  `json:"source_duplicates"`
	SourceStreamChanges int64  `json:"source_stream_changes"`
	PriorEvents         int64  `json:"prior_events"`
	LastPage            int64  `json:"last_event_page"`
	LastPosition        int    `json:"last_event_position"`
	Files               int    `json:"committed_files"`
	Bytes               int64  `json:"committed_bytes"`
	Events              int64  `json:"committed_events"`
	Pending             bool   `json:"pending_publication"`
	Remaining           int64  `json:"remaining_events"`
	Available           int64  `json:"available_bytes"`
}

var (
	errWazuh     = errors.New("Wazuh private spool, source binding or publication history inconsistent")
	errWazuhDisk = errors.New("Wazuh local file or free space limit reached")
)

func (c WazuhConfig) room(size int64) bool {
	free, err := wazuhFree(c.Output)
	return err == nil && free-size-128*1024 >= c.MinFreeBytes
}

// The source has already removed sensitive values. This consumer narrows it
// again and uses destination-scoped, domain-separated references. Do not
// expose source IDs, source URLs, event sequence numbers, task IDs or raw text.
func wazuhLine(key string, e siem.Event) ([]byte, error) {
	if !siem.ValidExternal(e) {
		return nil, errLocal
	}
	fields := map[string]any{
		"schema_version": 1,
		"event_ref":      privacy.Digest(key, "wazuh-event-v1:"+e.Event.ID, 64),
		"observed_at":    e.Timestamp.UTC().Format(time.RFC3339Nano),
		"source":         e.Sahara.Source, "protocol": e.Network.Protocol, "action": e.Event.Action,
		"outcome": e.Event.Outcome, "severity": e.Event.Severity,
	}
	if e.Sahara.SessionID != "" {
		fields["session_ref"] = privacy.Digest(key, "wazuh-session-v1:"+e.Sahara.SessionID, 64)
	}
	if risk := e.Sahara.Risk; risk != nil {
		fields["risk_level"] = risk.Level
		fields["risk_reason"] = risk.Reason
	}
	if len(e.Sahara.EvidenceGaps) > 0 {
		fields["evidence_gaps"] = e.Sahara.EvidenceGaps
	}
	if len(e.Sahara.Stages) > 0 {
		fields["stages"] = e.Sahara.Stages
	}
	line, err := json.Marshal(map[string]any{"integration": "sahara", "sahara": fields})
	if err != nil || len(line) >= 4096 {
		return nil, errLocal
	}
	return append(line, '\n'), nil
}

type wazuhPosition struct {
	Page  int64
	Pos   int
	Chain string
}
type wazuhFile struct {
	wazuhPosition
	Index, Rows int
	Size        int64
	Digest      string
	Pending     bool
}

func (f wazuhFile) name() string { return fmt.Sprintf("sahara-%08d.jsonl", f.Index) }

// Rebuild one page at a time from the immutable ECS segments. Verify the
// ledger transitions again, including pages with only gaps or duplicates.
func (l *ledger) walkWazuh(ctx context.Context, source Report, key string, visit func(wazuhPosition, []byte) error) error {
	pos := wazuhPosition{Chain: source.Origin}
	var stream string
	var cursor, n int64
	for page := int64(1); page <= source.Pages; page++ {
		tx, err := l.db.BeginTx(ctx, nil)
		if err != nil {
			return errLocal
		}
		var id, checksum string
		var start, through, added int64
		err = tx.QueryRowContext(ctx, "SELECT stream,start,cursor,added,digest FROM pages WHERE id=? AND pending IS NULL", page).
			Scan(&id, &start, &through, &added, &checksum)
		if err != nil || !validStream(id) || !digestPattern.MatchString(checksum) || added < 0 || added > 500 || through < start ||
			(id == stream && start != cursor) || (id != stream && start != 0) {
			tx.Rollback()
			return errLocal
		}
		var jobs []job
		if added > 0 {
			jobs, err = readSegment(ctx, tx, l.dir, "ecs", page)
		}
		if tx.Rollback() != nil || err != nil || int64(len(jobs)) != added {
			return errLocal
		}
		pos.Chain = digest([]byte(fmt.Sprintf("%s/%s/%d/%d/%s", pos.Chain, id, start, through, checksum)))
		pos.Page = page
		stream, cursor = id, through
		last := start
		for _, item := range jobs {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			var e siem.Event
			if json.Unmarshal(item.payload, &e) != nil || e.Event.Sequence <= last || e.Event.Sequence > cursor {
				return errLocal
			}
			line, err := wazuhLine(key, e)
			if err != nil {
				return err
			}
			last = e.Event.Sequence
			pos.Pos = item.pos
			if err = visit(pos, line); err != nil {
				return err
			}
			n++
		}
	}
	if n != source.Events || stream != source.Stream || cursor != source.Cursor {
		return errLocal
	}
	return nil
}

// Wazuh materializes a verified local stream. A committed file means durable
// local publication only. The log collector never acknowledges it here.
func Wazuh(ctx context.Context, c WazuhConfig, readonly bool) (r WazuhReport, err error) {
	r.State, r.Confirmation = "error", "local_files_only"
	if c.Directory == "" || c.Output == "" || c.State == "" || readonly && c.Previous != "" || !readonly && (c.RotateBytes < 4096 || c.RotateBytes > maxSegmentBytes ||
		c.MaxBytes < 4096 || c.MaxBytes > 8<<30 || c.MinFreeBytes < 1<<20 || c.MinFreeBytes > 1<<50 || c.MaxFiles < 1 || c.MaxFiles > 200) {
		return r, errWazuh
	}
	// Check actual paths, including the nearest existing parent of a new
	// destination. Control state and ECS exports are always read-only here.
	for _, p := range []*string{&c.Directory, &c.State, &c.Output} {
		*p, err = filepath.Abs(*p)
		if err != nil {
			return r, errWazuh
		}
		real, e := filepath.EvalSymlinks(*p)
		if p == &c.Output && !readonly && errors.Is(e, os.ErrNotExist) {
			parent, pe := filepath.EvalSymlinks(filepath.Dir(*p))
			real, e = filepath.Join(parent, filepath.Base(*p)), pe
		}
		if e != nil || !strings.EqualFold(real, *p) {
			return r, errWazuh
		}
	}
	for _, p := range []string{c.State, c.Directory} {
		a, b := strings.ToLower(p)+string(os.PathSeparator), strings.ToLower(c.Output)+string(os.PathSeparator)
		if strings.HasPrefix(a, b) || strings.HasPrefix(b, a) {
			return r, errWazuh
		}
	}
	l, err := openLedger(ctx, c.Directory, "", "", true)
	if err != nil {
		return r, err
	}
	defer l.db.Close()
	var source Report
	if l.inspect(ctx, true, &source) != nil || source.Format != "ecs" || source.Pending {
		return r, errLocal
	}
	r.SourcePages, r.SourceEvents, r.SourceMissing = source.Pages, source.Events, source.Missing
	r.SourceDuplicates, r.SourceStreamChanges = source.Duplicates, source.StreamChanges
	r.Remaining = source.Events
	bind := digest([]byte("wazuh-source-v1\x00" + source.Origin + "\x00" + c.State + "\x00" + c.Directory))
	var inherited *wazuhPrior
	if c.Previous != "" {
		inherited, err = previousWazuh(ctx, c, bind)
		if err != nil {
			return r, err
		}
	}
	if !readonly && privatefile.MkdirAll(c.Output) != nil || privatefile.CheckDirectory(c.Output) != nil {
		return r, errWazuh
	}
	r.Available, err = wazuhFree(c.Output)
	if err != nil {
		return r, errWazuh
	}
	if !readonly && !c.room(0) {
		r.State = "capacity_refused"
		return r, errWazuhDisk
	}
	store, files, err := openWazuh(ctx, c, bind, readonly, inherited)
	if err != nil {
		return r, err
	}
	defer store.db.Close()
	r.PriorEvents = store.prior.Events
	if r.PriorEvents > source.Events {
		return r, errWazuh
	}
	r.Remaining -= r.PriorEvents
	r.LastPage, r.LastPosition = store.prior.Page, store.prior.Pos
	var skipped int64
	var buf bytes.Buffer
	var end wazuhPosition
	rows := 0
	flush := func() error {
		if rows == 0 {
			return nil
		}
		f := wazuhFile{wazuhPosition: end, Index: r.Files + 1, Rows: rows, Size: int64(buf.Len()), Digest: digest(buf.Bytes())}
		if r.Files < len(files) {
			expected := files[r.Files]
			f.Pending = expected.Pending
			if f != expected {
				return errWazuh
			}
		} else {
			if readonly {
				return errWazuh
			}
			if r.Files >= c.MaxFiles || r.Bytes+f.Size > c.MaxBytes || !c.room(f.Size) {
				return errWazuhDisk
			}
			if err := store.reserve(ctx, f); err != nil {
				return err
			}
			f.Pending = true
		}
		r.Pending = f.Pending
		if f.Pending && !readonly {
			if r.Files >= c.MaxFiles || r.Bytes+f.Size > c.MaxBytes || !c.room(f.Size) {
				return errWazuhDisk
			}
			if err := store.publish(ctx, f, buf.Bytes()); err != nil {
				return err
			}
			r.Pending = false
		} else {
			if err := store.verifyFile(f); err != nil {
				return err
			}
			if f.Pending {
				if err := store.checkStage(f, buf.Bytes(), false); err != nil {
					return err
				}
			}
		}
		if !r.Pending {
			r.LastPage, r.LastPosition = f.Page, f.Pos
			r.Files++
			r.Bytes += f.Size
			r.Events += int64(rows)
			r.Remaining -= int64(rows)
		}
		buf.Reset()
		rows = 0
		return nil
	}
	err = l.walkWazuh(ctx, source, store.key, func(pos wazuhPosition, line []byte) error {
		if skipped < r.PriorEvents {
			skipped++
			if skipped == r.PriorEvents && pos != store.prior.wazuhPosition {
				return errWazuh
			}
			return nil
		}
		if r.Pending || readonly && r.Files >= len(files) {
			return nil
		}
		if r.Files >= len(files) && int64(buf.Len()+len(line)) > c.RotateBytes {
			if err := flush(); err != nil {
				return err
			}
		}
		if buf.Len()+len(line) > maxSegmentBytes {
			return errWazuh
		}
		buf.Write(line)
		end = pos
		rows++
		if r.Files < len(files) && rows == files[r.Files].Rows {
			return flush()
		}
		return nil
	})
	if err == nil {
		err = flush()
	}
	if err != nil {
		if errors.Is(err, errWazuhDisk) {
			r.State = "capacity_refused"
		}
		return r, err
	}
	if r.Files < len(files) && (!r.Pending || r.Files != len(files)-1) {
		return r, errWazuh
	}
	r.State = "current"
	if r.Remaining > 0 {
		r.State = "behind"
	}
	if r.Pending {
		r.State = "pending"
	}
	return r, nil
}
