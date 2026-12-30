package app

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/updates"
)

// A fresh, exclusive receipt is the commit point. Never replace a pointer,
// symlink or executable. An independently retained head detects a missing
// tail even when the last change added no directory.
const maxInstallChanges = 3 * maxHistory

type installReceipt struct {
	Number   int       `json:"number"`
	When     time.Time `json:"committed_at"`
	Action   string    `json:"action"`
	Sequence uint64    `json:"sequence"`
	Version  string    `json:"version"`
	Schema   int       `json:"control_schema"`
	Manifest string    `json:"manifest_sha256"`
	Program  string    `json:"program_sha256"`
	Snapshot string    `json:"snapshot_sha256"`
	Trust    string    `json:"trust_sha256"`
	Previous string    `json:"previous_head"`
	Head     string    `json:"head"`
}

func (o installOptions) signReceipt(r installReceipt, key string) string {
	r.Head = ""
	m := hmac.New(sha256.New, []byte(key))
	m.Write([]byte("sahara/update-install/v1\x00"))
	_ = json.NewEncoder(m).Encode([]string{o.site, o.root, o.cache})
	_ = json.NewEncoder(m).Encode(r)
	return hex.EncodeToString(m.Sum(nil))
}

func installReceiptName(number int) string {
	return fmt.Sprintf("change-%04d.json", number)
}

func installDir(sequence uint64) string {
	return fmt.Sprintf("release-%020d", sequence)
}

func installProgram(sequence uint64) string {
	name := "sahara"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(installDir(sequence), name)
}

type installState struct {
	last                                 installReceipt
	highest, pending, selected, previous uint64
	releases                             map[uint64]updates.Manifest
}

// A superseding release may replace an expired pending choice. It cannot
// reset the high water mark, change the current selection or fabricate a
// rollback target. A rollback consumes its one permitted predecessor.
func (s *installState) advance(r installReceipt, m updates.Manifest) error {
	if r.Number != s.last.Number+1 || r.Number > maxInstallChanges || r.Sequence == 0 ||
		r.When.Before(s.last.When) || r.When.Before(m.Issued) || !r.When.Before(m.Expires) ||
		r.Sequence != m.Sequence || r.Version != m.Version || r.Schema != m.Schema || r.Schema != store.SchemaVersion ||
		r.Previous != s.last.Head || !proofDigest(r.Trust) || !proofDigest(r.Snapshot) {
		return errInstallJournal
	}
	a, err := m.Program(runtime.GOOS + "/" + runtime.GOARCH)
	if err != nil || r.Program != a.SHA256 {
		return errInstallJournal
	}
	switch r.Action {
	case "install":
		if s.highest != 0 && m.Follows(s.releases[s.highest]) != nil {
			return updates.ErrReplay
		}
		s.highest, s.pending = r.Sequence, r.Sequence
		s.releases[r.Sequence] = m
	case "activate":
		if s.pending != r.Sequence {
			return errInstallChoice
		}
		s.previous, s.selected, s.pending = s.selected, r.Sequence, 0
	case "rollback":
		if s.pending != 0 || r.Sequence != s.previous || s.selected == 0 {
			return errInstallChoice
		}
		s.selected, s.previous = s.previous, 0
	default:
		return errInstallJournal
	}
	s.last = r
	return nil
}

func installCount(dir string, limit int) (int, error) {
	if privatefile.CheckDirectory(dir) != nil {
		return 0, errInstallJournal
	}
	f, err := os.Open(dir)
	if err != nil {
		return 0, errInstallJournal
	}
	defer f.Close()
	names, err := f.Readdirnames(limit + 1)
	if err != nil || len(names) > limit {
		return 0, errInstallJournal
	}
	return len(names), nil
}

func (o installOptions) localRelease(seq uint64, digest string) (updateCandidate, error) {
	dir := filepath.Join(o.root, installDir(seq))
	if count, err := installCount(dir, 5); err != nil || count != 5 {
		return updateCandidate{}, errInstallJournal
	}
	c, err := loadUpdate(dir, o.trust)
	if err != nil || c.manifest.Sequence != seq || updates.Digest(c.raw) != digest {
		return updateCandidate{}, errInstallJournal
	}
	info, err := privatefile.StatRegular(filepath.Join(o.root, installProgram(seq)))
	if err != nil || info.Size() != c.entry.Bytes || runtime.GOOS != "windows" && (info.Mode().Perm() != 0700 || info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0) {
		return updateCandidate{}, errInstallJournal
	}
	return c, nil
}

func (o installOptions) readInstall(ctx context.Context, h updateHistory, key string) (installState, error) {
	s := installState{last: installReceipt{Head: "new"}, releases: make(map[uint64]updates.Manifest)}
	if !o.unchanged(h) {
		return s, errInstallJournal
	}
	if o.head == "new" && o.op != "reconcile" {
		if _, err := os.Lstat(o.root); !os.IsNotExist(err) {
			return s, errInstallRoot
		}
		return s, nil
	}
	items, err := installCount(o.root, maxHistory+maxInstallChanges)
	if err != nil || items < 2 {
		return s, errInstallJournal
	}
	for s.last.Number+len(s.releases) < items {
		if err := ctx.Err(); err != nil {
			return s, err
		}
		file := filepath.Join(o.root, installReceiptName(s.last.Number+1))
		raw, err := readUpdateFile(file, 4096)
		var r installReceipt
		if err != nil || json.Unmarshal(raw, &r) != nil || r.When.After(time.Now()) ||
			!hmac.Equal([]byte(r.Head), []byte(o.signReceipt(r, key))) ||
			!proofDigest(r.Manifest) || h.records[r.Sequence] != r.Manifest {
			return s, errInstallJournal
		}
		b, _ := json.Marshal(r)
		if !bytes.Equal(b, raw) {
			return s, errInstallJournal
		}
		m := s.releases[r.Sequence]
		if r.Action == "install" {
			c, err := o.localRelease(r.Sequence, r.Manifest)
			if err != nil {
				return s, err
			}
			m = c.manifest
		}
		if s.advance(r, m) != nil {
			return s, errInstallJournal
		}
	}
	if items != s.last.Number+len(s.releases) {
		return s, errInstallJournal
	}
	if o.op == "reconcile" {
		// Only the final, fully authenticated successor of the independently
		// retained head may be returned. This check cannot advance or repair
		// history, accept other actions, or skip unacknowledged receipts.
		if s.last.Previous != o.head || s.last.Action != o.expectedAction || s.last.Sequence != o.sequence || s.last.Program != o.program || s.last.Snapshot != o.expectedSnapshot || s.last.Trust != o.pin {
			return s, errInstallReconcile
		}
	} else if s.last.Head != o.head {
		return s, errInstallJournal
	}
	// Bound full program I/O to reachable versions. All older releases had
	// their signatures, provenance, cache links and file layout checked above.
	for _, seq := range []uint64{s.selected, s.pending, s.previous} {
		if seq == 0 {
			continue
		}
		c, err := o.localRelease(seq, h.records[seq])
		if err != nil {
			return s, err
		}
		if err := c.program(ctx, filepath.Join(o.root, installProgram(seq)), io.Discard); err != nil {
			return s, err
		}
	}
	if !o.unchanged(h) {
		return s, errInstallJournal
	}
	return s, nil
}
