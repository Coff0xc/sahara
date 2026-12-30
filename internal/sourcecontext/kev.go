package sourcecontext

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/storage"
)

const (
	maxKEVBytes = 8 << 20
	maxKEVRows  = 10000
)

var (
	kevID      = regexp.MustCompile(`^CVE-[0-9]{4}-[0-9]{4,19}$`)
	kevVersion = regexp.MustCompile(`^[0-9]{1,8}([.][0-9]{1,8}){0,4}$`)
	kevLabel   = regexp.MustCompile(`^[\pL\pN ._()+,&/'-]{1,128}$`)
)

type KEVItem struct {
	CVEID     string `json:"cve_id"`
	DateAdded string `json:"date_added"`
	Vendor    string `json:"vendor"`
	Product   string `json:"product"`
}

type KEVReport struct {
	Status         string    `json:"status"`
	ManualReview   bool      `json:"manual_review"`
	Items          []KEVItem `json:"items"`
	Source         string    `json:"source,omitempty"`
	CatalogVersion string    `json:"catalog_version,omitempty"`
	DateReleased   string    `json:"date_released,omitempty"`
	CatalogSHA256  string    `json:"catalog_sha256,omitempty"`
}

// KEVContext is a read-only projection for previously cited public IDs. It
// never creates a finding or changes the review status of the investigation.
// A nil reference slice means the caller could not read the investigation.
func KEVContext(state string, references []string, anomaly bool) KEVReport {
	out := KEVReport{Status: "unavailable", ManualReview: anomaly, Items: []KEVItem{}}
	if references == nil {
		return out
	}
	wanted := make(map[string]bool)
	for _, id := range references {
		if kevID.MatchString(id) {
			wanted[id] = true
		}
	}
	if len(wanted) == 0 {
		out.Status = "no_references"
		return out
	}
	file, pin := os.Getenv("SAHARA_KEV_FILE"), os.Getenv("SAHARA_KEV_SHA256")
	if state == "" || file == "" || len(pin) != sha256.Size*2 {
		return out
	}
	current, err := storage.CanonicalDirectory(state)
	if err != nil || Managed(current) {
		return out
	}
	raw := referenceBytes(current, file, ".json", maxKEVBytes)
	if raw == nil {
		return out
	}
	defer clear(raw)
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != pin {
		return out
	}
	report, ok := projectKEV(raw, wanted, time.Now())
	if !ok {
		return out
	}
	report.CatalogSHA256 = pin
	report.ManualReview = anomaly
	return report
}

// Read exact KEV keys, ignoring all narrative fields, instructions and links.
// Validate the whole snapshot before exposing even one row.
func projectKEV(raw []byte, wanted map[string]bool, now time.Time) (KEVReport, bool) {
	var header map[string]json.RawMessage
	if len(raw) > maxKEVBytes || !utf8.Valid(raw) || canonical.ValidateUniqueJSONKeys(raw) != nil ||
		json.Unmarshal(raw, &header) != nil {
		return KEVReport{}, false
	}
	var version, published string
	var count int
	if json.Unmarshal(header["catalogVersion"], &version) != nil || !kevVersion.MatchString(version) ||
		json.Unmarshal(header["dateReleased"], &published) != nil ||
		json.Unmarshal(header["count"], &count) != nil || count < 1 || count > maxKEVRows {
		return KEVReport{}, false
	}
	released, err := time.Parse(time.RFC3339Nano, published)
	if err != nil || !strings.HasSuffix(published, "Z") || released.After(now) || released.Year() < 2021 {
		return KEVReport{}, false
	}
	decoder := json.NewDecoder(bytes.NewReader(header["vulnerabilities"]))
	if start, err := decoder.Token(); err != nil || start != json.Delim('[') {
		return KEVReport{}, false
	}
	seen := make(map[string]bool, count)
	items := []KEVItem{}
	for decoder.More() {
		var row map[string]json.RawMessage
		var item KEVItem
		if len(seen) >= count || decoder.Decode(&row) != nil ||
			json.Unmarshal(row["cveID"], &item.CVEID) != nil || !kevID.MatchString(item.CVEID) || seen[item.CVEID] ||
			json.Unmarshal(row["dateAdded"], &item.DateAdded) != nil {
			return KEVReport{}, false
		}
		added, err := time.Parse(time.DateOnly, item.DateAdded)
		if err != nil || added.Year() < 2021 || added.After(released) {
			return KEVReport{}, false
		}
		seen[item.CVEID] = true
		if !wanted[item.CVEID] {
			continue
		}
		if json.Unmarshal(row["vendorProject"], &item.Vendor) != nil ||
			json.Unmarshal(row["product"], &item.Product) != nil ||
			!safeKEVLabel(item.Vendor) || !safeKEVLabel(item.Product) {
			return KEVReport{}, false
		}
		items = append(items, item)
	}
	if end, err := decoder.Token(); err != nil || end != json.Delim(']') || len(seen) != count {
		return KEVReport{}, false
	}
	out := KEVReport{Status: "not_listed", Items: items, Source: "CISA KEV", CatalogVersion: version,
		DateReleased: released.UTC().Format(time.RFC3339Nano)}
	if len(items) > 0 {
		out.Status = "listed"
		slices.SortFunc(items, func(a, b KEVItem) int { return strings.Compare(a.CVEID, b.CVEID) })
	}
	return out, true
}

func safeKEVLabel(label string) bool {
	return kevLabel.MatchString(label) && strings.TrimSpace(label) != "" && !strings.Contains(label, "//")
}
