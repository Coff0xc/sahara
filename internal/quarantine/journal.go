// Package quarantine holds operator-submitted files in a separate local vault.
// No API returns the original bytes. This is not a content parser or scanner.
package quarantine

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/fernet"
	"github.com/google/uuid"
)

const (
	MaxFile        = 8 << 20
	MaxCapacityMiB = 256
	MaxSamples     = 2048
	MaxChanges     = 16384
	maxReceipt     = 4096
	maxCipher      = 12 << 20
	format         = "sahara-quarantine-v1"
)

var (
	ErrRequest           = errors.New("quarantine: invalid request")
	ErrPrivate           = errors.New("quarantine: private local files in separate directories required")
	ErrUnavailable       = errors.New("quarantine: storage unavailable or busy")
	ErrInvalid           = errors.New("quarantine: key, ledger or content verification failed")
	ErrChanged           = errors.New("quarantine: inventory head changed; inspect before retrying")
	ErrTime              = errors.New("quarantine: clock precedes last recorded operation")
	ErrCapacity          = errors.New("quarantine: configured capacity or journal limit reached")
	ErrDuplicate         = errors.New("quarantine: this file is already retained for the event")
	ErrAnalysisDuplicate = errors.New("quarantine: analysis report ID already recorded")
	ErrDigest            = errors.New("quarantine: input file or digest mismatch")
	ErrState             = errors.New("quarantine: sample absent, expired or incompatible with requested action")
	ErrRetain            = errors.New("quarantine: review, hold or retention prevents expiry")
)

// Review and EventID are supplied by the operator. Neither is proof of
// provenance, attribution, an external analysis or a threat determination.
type Sample struct {
	Custodian      string    `json:"custodian_id,omitempty"`
	LatestAnalysis *Analysis `json:"latest_analysis,omitempty"`
	ID             string    `json:"id"`
	EventID        string    `json:"event_id"`
	SHA256         string    `json:"sha256"`
	Bytes          int64     `json:"bytes"`
	Shape          string    `json:"shape"`
	Imported       time.Time `json:"imported_at"`
	Due            time.Time `json:"due_at"`
	Review         string    `json:"review"`
	Hold           bool      `json:"hold"`
	Expired        bool      `json:"expired"`
	Eligible       bool      `json:"eligible_for_expiry"`
	Revision       int       `json:"revision"`
}

type Analysis struct {
	Report casework.AnalysisReport `json:"report"`
	SHA256 string                  `json:"report_sha256"`
}

type Change struct {
	Custodian string    `json:"custodian_id,omitempty"`
	Analysis  *Analysis `json:"analysis,omitempty"`
	Sequence  int       `json:"sequence"`
	Operation string    `json:"operation"`
	At        time.Time `json:"at"`
	Review    string    `json:"review,omitempty"`
}

type Report struct {
	Format         string     `json:"format"`
	Action         string     `json:"action"`
	Vault          string     `json:"vault"`
	Head           string     `json:"head"`
	CheckedAt      time.Time  `json:"checked_at"`
	AsOf           *time.Time `json:"as_of,omitempty"`
	LedgerEntries  int        `json:"ledger_entries"`
	Capacity       int64      `json:"capacity_bytes"`
	Retention      int        `json:"retention_days"`
	Retained       int        `json:"retained"`
	RetainedBytes  int64      `json:"retained_bytes"`
	Held           int        `json:"held"`
	Pending        int        `json:"pending_review"`
	Benign         int        `json:"reviewed_benign"`
	Inconclusive   int        `json:"reviewed_inconclusive"`
	Suspicious     int        `json:"reviewed_suspicious"`
	Blocked        int        `json:"due_but_protected"`
	OldestPending  *time.Time `json:"oldest_pending_at,omitempty"`
	NextDue        *time.Time `json:"next_due_at,omitempty"`
	RemainingSlots int        `json:"remaining_sample_slots"`
	FreeChanges    int        `json:"unreserved_changes"`
	Due            int        `json:"due"`
	Eligible       int        `json:"eligible_for_expiry"`
	Expired        int        `json:"expired"`
	BodiesVerified int        `json:"bodies_verified"`
	Sample         *Sample    `json:"sample,omitempty"`
	History        []Change   `json:"history,omitempty"`
	Matches        int        `json:"matches,omitempty"`
	Items          []Sample   `json:"items,omitempty"`
	NextOffset     int        `json:"next_offset,omitempty"`
}

type keyFile struct {
	Format  string `json:"format"`
	Vault   string `json:"vault"`
	Journal string `json:"journal"`
	Body    string `json:"body"`
}

type keys struct {
	vault, fingerprint string
	journal, body      *fernet.Key
}

func generateKey() ([]byte, error) {
	journal, err := fernet.GenerateKey()
	if err != nil {
		return nil, ErrUnavailable
	}
	body, err := fernet.GenerateKey()
	if err != nil || journal == body {
		return nil, ErrUnavailable
	}
	return json.Marshal(keyFile{format + "/key", uuid.NewString(), journal, body})
}

func parseKey(raw []byte) (keys, error) {
	var k keyFile
	if !canonicalJSON(raw, &k) || k.Format != format+"/key" || !id(k.Vault) || k.Body == k.Journal {
		return keys{}, ErrInvalid
	}
	journal, e1 := fernet.ParseKey(k.Journal)
	body, e2 := fernet.ParseKey(k.Body)
	if e1 != nil || e2 != nil {
		return keys{}, ErrInvalid
	}
	return keys{k.Vault, digest(raw), journal, body}, nil
}

func canonicalJSON(raw []byte, dest any) bool {
	if json.Unmarshal(raw, dest) != nil {
		return false
	}
	canonical, err := json.Marshal(dest)
	return err == nil && bytes.Equal(raw, canonical)
}

func id(v string) bool {
	u, err := uuid.Parse(v)
	return err == nil && u != uuid.Nil && u.String() == v
}

func digest(v []byte) string {
	h := sha256.Sum256(v)
	return hex.EncodeToString(h[:])
}

func pin(s string) bool {
	if len(s) != 64 {
		return false
	}
	b, err := hex.DecodeString(s)
	return err == nil && hex.EncodeToString(b) == s
}

func shape(data []byte) string {
	if bytes.IndexByte(data, 0) >= 0 {
		return "contains_nul"
	}
	if utf8.Valid(data) {
		return "utf8_without_nul"
	}
	return "other_bytes"
}

// Only append-only encrypted receipts carry state. The receipt digest is
// used as a consistency cursor, and can also be held outside the vault.
type receipt struct {
	Change
	Vault       string `json:"vault"`
	Previous    string `json:"previous"`
	KeyPin      string `json:"key_sha256,omitempty"`
	CapacityMiB int    `json:"capacity_mib,omitempty"`
	Retention   int    `json:"retention_days,omitempty"`
	ID          string `json:"id,omitempty"`
	EventID     string `json:"event_id,omitempty"`
	SHA256      string `json:"sha256,omitempty"`
	Bytes       int64  `json:"bytes,omitempty"`
	Shape       string `json:"shape,omitempty"`
	Cipher      string `json:"body_sha256,omitempty"`
}

type entry struct {
	Sample
	cipher  string
	seq     int
	changes []Change
}

type ledger struct {
	vault, head    string
	last           time.Time
	sequence       int
	capacity, used int64
	retention      int
	order          []*entry
	items          map[string]*entry
	live           map[int]*entry
	hashes         map[[2]string]bool
	analyses       map[string]bool
	held, pending  int
}

func newLedger(vault string) *ledger {
	return &ledger{vault: vault, analyses: make(map[string]bool), items: make(map[string]*entry), live: make(map[int]*entry), hashes: make(map[[2]string]bool)}
}

func (l *ledger) next(action string, at time.Time) receipt {
	return receipt{Vault: l.vault, Previous: l.head, Change: Change{Sequence: l.sequence + 1, Operation: action, At: at.UTC()}}
}

func (r receipt) validImport() bool {
	return id(r.ID) && id(r.EventID) && pin(r.SHA256) && pin(r.Cipher) &&
		r.Bytes > 0 && r.Bytes <= MaxFile && (r.Shape == "utf8_without_nul" || r.Shape == "contains_nul" || r.Shape == "other_bytes")
}

func validReview(value string) bool {
	return value == "benign" || value == "suspicious" || value == "inconclusive"
}

func validLimits(capacity, days int) bool {
	return capacity >= 1 && capacity <= MaxCapacityMiB && days >= 1 && days <= 365
}

// apply also validates every state transition when replaying a closed database.
// Reserve space to review, remove holds and retire all currently retained files.
func (l *ledger) apply(r receipt, head string) error {
	if r.At.IsZero() || r.At.Location() != time.UTC || r.At.Before(l.last) || r.Sequence != l.sequence+1 ||
		r.Vault != l.vault || r.Previous != l.head || !pin(head) {
		return ErrInvalid
	}
	expected := l.next(r.Operation, r.At)
	var item *entry
	used, live, pending, held := l.used, len(l.live), l.pending, l.held
	switch r.Operation {
	case "init":
		if r.Sequence != 1 || !pin(r.KeyPin) || !validLimits(r.CapacityMiB, r.Retention) {
			return ErrRequest
		}
		expected.KeyPin = r.KeyPin
		expected.CapacityMiB, expected.Retention = r.CapacityMiB, r.Retention
	case "import":
		if r.Custodian != "" && !id(r.Custodian) {
			return ErrRequest
		}
		expected.Custodian = r.Custodian
		if l.sequence == 0 || !r.validImport() || l.items[r.ID] != nil {
			return ErrInvalid
		}
		if l.hashes[[2]string{r.EventID, r.SHA256}] {
			return ErrDuplicate
		}
		if len(l.order) >= MaxSamples || used+r.Bytes > l.capacity {
			return ErrCapacity
		}
		expected.ID, expected.EventID, expected.SHA256, expected.Bytes, expected.Shape, expected.Cipher = r.ID, r.EventID, r.SHA256, r.Bytes, r.Shape, r.Cipher
		used += r.Bytes
		live++
		pending++
		item = &entry{seq: r.Sequence, cipher: r.Cipher, Sample: Sample{Custodian: r.Custodian, ID: r.ID, EventID: r.EventID, SHA256: r.SHA256, Bytes: r.Bytes, Shape: r.Shape,
			Imported: r.At, Due: r.At.AddDate(0, 0, l.retention), Review: "pending"}}
	case "hold", "unhold", "review", "expire", "analysis":
		expected.ID = r.ID
		item = l.items[r.ID]
		if item == nil || item.Expired {
			return ErrState
		}
		switch r.Operation {
		case "analysis":
			if !id(r.Custodian) || item.Custodian != "" && item.Custodian != r.Custodian || r.Analysis == nil || !pin(r.Analysis.SHA256) {
				return ErrRequest
			}
			a := r.Analysis.Report
			if !a.Valid() || a.Event != item.EventID || a.Sample != item.SHA256 || a.Analyst == r.Custodian || a.At > r.At.UnixMilli() {
				return ErrDigest
			}
			if l.analyses[a.ID] {
				return ErrAnalysisDuplicate
			}
			expected.Analysis, expected.Custodian = r.Analysis, r.Custodian
		case "hold":
			if item.Hold {
				return ErrState
			}
			held++
		case "unhold":
			if !item.Hold {
				return ErrState
			}
			held--
		case "review":
			if !validReview(r.Review) || r.Review == item.Review {
				return ErrState
			}
			expected.Review = r.Review
			if item.Review == "pending" {
				pending--
			}
		case "expire":
			if !item.canExpire(r.At) {
				return ErrRetain
			}
			live--
			used -= item.Bytes
		}
	default:
		return ErrRequest
	}
	if r != expected {
		return ErrInvalid
	}
	if r.Sequence+live+held+pending > MaxChanges {
		return ErrCapacity
	}
	if r.Operation == "init" {
		l.capacity = int64(r.CapacityMiB) << 20
		l.retention = r.Retention
	} else {
		item.Revision++
		item.changes = append(item.changes, r.Change)
		switch r.Operation {
		case "import":
			l.order = append(l.order, item)
			l.items[item.ID] = item
			l.live[item.seq] = item
			l.hashes[[2]string{item.EventID, item.SHA256}] = true
		case "analysis":
			item.Custodian, item.LatestAnalysis = r.Custodian, r.Analysis
			l.analyses[r.Analysis.Report.ID] = true
		case "review":
			item.Review = r.Review
		case "hold", "unhold":
			item.Hold = r.Operation == "hold"
		case "expire":
			item.Expired = true
			delete(l.live, item.seq)
			delete(l.hashes, [2]string{item.EventID, item.SHA256})
		}
	}
	l.sequence, l.head, l.last, l.used, l.pending, l.held = r.Sequence, head, r.At, used, pending, held
	return nil
}

func (item *entry) canExpire(at time.Time) bool {
	return !item.Expired && !item.Hold && item.Review != "pending" && !item.Due.After(at)
}

func (item *entry) snapshot(at time.Time) Sample {
	snap := item.Sample
	snap.Eligible = item.canExpire(at)
	return snap
}
