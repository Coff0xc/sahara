package sourcecontext

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"time"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/storage"
)

const (
	IndicatorFormat  = "sahara-source-indicators-v1"
	maxIndicatorSize = 4 << 20
	maxIndicators    = 10000
	indicatorClock   = "2006-01-02T15:04:05Z"
)

var (
	ErrIndicatorFile   = errors.New("cannot verify private *.indicators.json file outside control state")
	ErrIndicatorPin    = errors.New("source indicator file does not match the required SHA-256")
	ErrIndicatorFormat = errors.New("invalid source indicator document or limit exceeded")
	ErrIndicatorWindow = errors.New("source indicator publication is not current")
)

// The projection never includes an address, supplier text or a source file name.
type IndicatorResult struct {
	Status      string `json:"status"`
	PublishedAt int64  `json:"published_at,omitempty"`
	ExpiresAt   int64  `json:"expires_at,omitempty"`
	Category    string `json:"category,omitempty"`
	Confidence  string `json:"confidence,omitempty"`
	ValidFrom   int64  `json:"valid_from,omitempty"`
	ValidUntil  int64  `json:"valid_until,omitempty"`
	Observation string `json:"observation,omitempty"`
}

type IndicatorSummary struct {
	Format      string `json:"format"`
	SHA256      string `json:"sha256"`
	CheckedAt   int64  `json:"checked_at"`
	PublishedAt int64  `json:"published_at"`
	ExpiresAt   int64  `json:"expires_at"`
	Entries     int    `json:"entries"`
	Active      int    `json:"active"`
	Expired     int    `json:"expired"`
	Withdrawn   int    `json:"withdrawn"`
	TorExits    int    `json:"tor_exits,omitempty"`
	VPNReceipts int    `json:"vpn_receipts,omitempty"`
}

type indicator struct {
	from, until          int64
	category, confidence string
	withdrawn            bool
}

type indicatorIndex struct {
	format, version    string
	bundle             *sourceBundle
	published, expires int64
	entries            map[netip.Addr]indicator
}

func stamp(value string) int64 {
	t, err := time.Parse(indicatorClock, value)
	if err != nil || t.Year() < 2000 || t.Year() > 2099 || t.Format(indicatorClock) != value {
		return 0
	}
	return t.Unix()
}

func parseIndicator(row map[string]string, published int64) (netip.Addr, indicator, error) {
	ip, ok := publicAddress(row["address"])
	from, until := stamp(row["valid_from"]), stamp(row["valid_until"])
	category, confidence := row["category"], row["confidence"]
	if len(row) != 6 || !ok || ip.String() != row["address"] ||
		from == 0 || from > published || until <= from || until-from > 90*86400 ||
		(category != "automation" && category != "abuse_report" && category != "shared_egress") ||
		(confidence != "low" && confidence != "moderate" && confidence != "high") ||
		(row["status"] != "active" && row["status"] != "withdrawn") {
		return netip.Addr{}, indicator{}, ErrIndicatorFormat
	}
	return ip, indicator{from: from, until: until, category: category, confidence: confidence, withdrawn: row["status"] == "withdrawn"}, nil
}

func parseIndicators(raw []byte) (*indicatorIndex, error) {
	// A map lookup enforces exact field spelling. A struct decoder alone would
	// case-fold JSON names. Reject duplicate keys at every level first.
	var header map[string]json.RawMessage
	if len(raw) > maxIndicatorSize || !utf8.Valid(raw) || canonical.ValidateUniqueJSONKeys(raw) != nil ||
		json.Unmarshal(raw, &header) != nil {
		return nil, ErrIndicatorFormat
	}
	var format, published, expires string
	if json.Unmarshal(header["format"], &format) != nil || !(format == IndicatorFormat && len(header) == 4 || format == BundleFormat && len(header) == 6) ||
		json.Unmarshal(header["published_at"], &published) != nil || json.Unmarshal(header["expires_at"], &expires) != nil {
		return nil, ErrIndicatorFormat
	}
	index := &indicatorIndex{format: format, published: stamp(published), expires: stamp(expires), entries: make(map[netip.Addr]indicator)}
	if index.published == 0 || index.expires <= index.published || index.expires-index.published > 30*86400 {
		return nil, ErrIndicatorFormat
	}
	decoder := json.NewDecoder(bytes.NewReader(header["entries"]))
	if token, err := decoder.Token(); err != nil || token != json.Delim('[') {
		return nil, ErrIndicatorFormat
	}
	for decoder.More() {
		var row map[string]string
		if len(index.entries) >= maxIndicators || decoder.Decode(&row) != nil {
			return nil, ErrIndicatorFormat
		}
		ip, entry, err := parseIndicator(row, index.published)
		if _, exists := index.entries[ip]; err != nil || exists {
			return nil, ErrIndicatorFormat
		}
		index.entries[ip] = entry
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim(']') {
		return nil, ErrIndicatorFormat
	}
	// An empty, current publication can explicitly replace a retired list.
	if format == BundleFormat {
		bundle, err := parseBundle(header, index.published, index.expires)
		if err != nil {
			return nil, err
		}
		index.bundle = bundle
	}
	return index, nil
}

func loadIndicators(state, path, pin string) (*indicatorIndex, error) {
	current, err := storage.CanonicalDirectory(state)
	if err != nil || Managed(current) {
		return nil, ErrIndicatorFile
	}
	raw := referenceBytes(current, path, ".indicators.json", maxIndicatorSize)
	if raw == nil {
		return nil, ErrIndicatorFile
	}
	defer clear(raw)
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != pin {
		return nil, ErrIndicatorPin
	}
	index, err := parseIndicators(raw)
	if err == nil {
		index.version = pin[:16]
	}
	return index, err
}

// CheckIndicators verifies the very same file type, state isolation, exact
// bytes, complete index and publication window used by the control process.
func CheckIndicators(state, path, pin string, now time.Time) (IndicatorSummary, error) {
	index, err := loadIndicators(state, path, pin)
	if err != nil {
		return IndicatorSummary{}, err
	}
	defer clear(index.entries)
	if now.Unix() < index.published || now.Unix() >= index.expires {
		return IndicatorSummary{}, ErrIndicatorWindow
	}
	out := IndicatorSummary{Format: index.format, SHA256: pin, CheckedAt: now.Unix(), PublishedAt: index.published, ExpiresAt: index.expires, Entries: len(index.entries)}
	if index.bundle != nil {
		out.TorExits, out.VPNReceipts = len(index.bundle.exits), len(index.bundle.receipts)
	}
	for _, record := range index.entries {
		switch {
		case record.withdrawn:
			out.Withdrawn++
		case now.Unix() >= record.until:
			out.Expired++
		default:
			out.Active++
		}
	}
	return out, nil
}

func (index *indicatorIndex) lookup(ip netip.Addr, observed float64, now time.Time) *IndicatorResult {
	if index == nil {
		return nil
	}
	if index.entries == nil || now.Unix() < index.published {
		return &IndicatorResult{Status: "unavailable"}
	}
	out := &IndicatorResult{PublishedAt: index.published, ExpiresAt: index.expires}
	if now.Unix() >= index.expires {
		out.Status = "stale"
		return out
	}
	item, found := index.entries[ip]
	switch {
	case !found:
		out.Status = "not_found"
	case item.withdrawn:
		out.Status = "withdrawn"
	case now.Unix() >= item.until:
		out.Status = "expired"
	default:
		out.Status, out.Category, out.Confidence = "matched", item.category, item.confidence
		out.ValidFrom, out.ValidUntil = item.from, item.until
		// A retrospective match must not imply the list was available at the
		// observation time. Compare the sealed observation, never a client timestamp.
		switch {
		case !(observed > 0 && observed <= float64(now.Unix())+float64(now.Nanosecond())/1e9):
			out.Observation = "unknown"
		case observed < float64(item.from):
			out.Observation = "before_validity"
		case observed < float64(index.published):
			out.Observation = "before_publication"
		default:
			out.Observation = "within_window"
		}
	}
	return out
}
