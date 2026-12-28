package analytics

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
)

// SiteArchive describes an independently verified, order-independent set of
// site signatures. Re-ingesting the same set cannot change the denominator.
type SiteArchive struct {
	VerifiedSites
	Collection string `json:"collection_sha256"`
	SQLDigest  string `json:"postgres_sql_sha256,omitempty"`
}

func ReadSites(source, trustFile, sqlFile string, now time.Time) (SiteArchive, error) {
	root, err := directory(source)
	if err != nil {
		return SiteArchive{}, err
	}
	pins, err := ReadTrust(trustFile)
	if err != nil {
		return SiteArchive{}, err
	}
	dir, err := os.Open(root)
	if err != nil {
		return SiteArchive{}, ErrSource
	}
	entries, err := dir.ReadDir(33)
	if closeErr := dir.Close(); (err != nil && err != io.EOF) || closeErr != nil || len(entries) < 2 || len(entries) > 32 {
		return SiteArchive{}, ErrSource
	}
	sites := make([]SignedSite, 0, len(entries))
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".site.json") {
			return SiteArchive{}, ErrSource
		}
		f, err := storage.OpenPrivate(filepath.Join(root, entry.Name()))
		if err != nil {
			return SiteArchive{}, ErrSource
		}
		data, err := io.ReadAll(io.LimitReader(f, 64<<10+1))
		if closeErr := f.Close(); err != nil || closeErr != nil || len(data) > 64<<10 || canonical.ValidateUniqueJSONKeys(data) != nil {
			return SiteArchive{}, ErrSource
		}
		var s SignedSite
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if dec.Decode(&s) != nil || dec.Decode(new(any)) != io.EOF {
			return SiteArchive{}, ErrSource
		}
		sites = append(sites, s)
	}
	verified, err := VerifySites(sites, pins, now)
	if err != nil {
		return SiteArchive{}, err
	}
	sort.Slice(sites, func(i, j int) bool { return sites[i].Summary.Site < sites[j].Summary.Site })
	var identity strings.Builder
	identity.WriteString("sahara-telemetry-collection-v1\n")
	for _, s := range sites {
		fmt.Fprintf(&identity, "%s %s %s\n", pins[s.Summary.Site].Lineage, s.Digest, s.Signature)
	}
	result := SiteArchive{VerifiedSites: verified, Collection: hash([]byte(identity.String()))}
	if sqlFile != "" {
		sql, err := postgresScript(sites, pins, result.Collection)
		if err != nil {
			return SiteArchive{}, err
		}
		if err := privatefile.WriteExclusive(sqlFile, sql); err != nil {
			return SiteArchive{}, ErrPath
		}
		result.SQLDigest = hash(sql)
	}
	return result, nil
}

// Only hex-encoded data reaches the SQL literal. The signed envelope stays
// whole for export and verification. Aggregate by exactly one collection:
// adjacent or repeated windows are never implicitly added together.
func postgresScript(sites []SignedSite, pins Trust, collection string) ([]byte, error) {
	var b bytes.Buffer
	b.WriteString(`BEGIN;
SET LOCAL search_path = pg_catalog;
CREATE SCHEMA IF NOT EXISTS sahara_analytics;
CREATE TABLE IF NOT EXISTS sahara_analytics.site_snapshot_v1 (
 collection text NOT NULL CHECK(length(collection)=64),
 lineage uuid NOT NULL,
 stream uuid NOT NULL,
 from_at timestamptz NOT NULL,
 until_at timestamptz NOT NULL CHECK(until_at>from_at),
 generated_at timestamptz NOT NULL,
 envelope jsonb NOT NULL,
 PRIMARY KEY (collection,lineage),
 UNIQUE(collection,stream)
);
CREATE INDEX IF NOT EXISTS site_snapshot_v1_window
 ON sahara_analytics.site_snapshot_v1(stream,from_at,until_at);
CREATE OR REPLACE VIEW sahara_analytics.site_totals_v1 AS
 SELECT collection,lineage,stream,from_at,until_at,generated_at,
 envelope->>'sha256' AS digest,
 (envelope#>>'{summary,totals,records}')::bigint AS records,
 (envelope#>>'{summary,totals,events_with_evidence_gaps}')::bigint AS gaps,
 envelope#>'{summary,by_protocol}' AS protocols,
 envelope->'by_task_family' AS tasks,
 envelope->'operations' AS operations
 FROM sahara_analytics.site_snapshot_v1;
`)
	for _, s := range sites {
		row := struct {
			Collection, Lineage string
			Site                SignedSite
		}{collection, pins[s.Summary.Site].Lineage, s}
		raw, err := json.Marshal(row)
		if err != nil {
			return nil, ErrSource
		}
		fmt.Fprintf(&b, `WITH src AS (SELECT convert_from(decode('%s','hex'),'UTF8')::jsonb AS v)
INSERT INTO sahara_analytics.site_snapshot_v1
 (collection,lineage,stream,from_at,until_at,generated_at,envelope)
 SELECT v->>'Collection',(v->>'Lineage')::uuid,(v#>>'{Site,summary,site_id}')::uuid,
 (v#>>'{Site,summary,from}')::timestamptz,(v#>>'{Site,summary,until}')::timestamptz,
 (v#>>'{Site,operations,generated_at}')::timestamptz,v->'Site' FROM src
 ON CONFLICT (collection,lineage) DO NOTHING;
`, hex.EncodeToString(raw))
	}
	b.WriteString("COMMIT;\n")
	return b.Bytes(), nil
}
