package casework

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/canonical"
)

const (
	MaxSegments    = 128
	MaxSources     = 256
	manifestFormat = "sahara-case-manifest-v1"
	manifestDomain = "sahara:case-manifest:v1\x00"
)

type Segment struct {
	Case     Case        `json:"case"`
	Format   string      `json:"format"`
	Digest   string      `json:"snapshot_sha256"`
	Stages   StageCounts `json:"stages"`
	Handoffs int         `json:"verified_handoffs"`
	Gaps     []Gap       `json:"gaps"`
}

// SourceRef binds an authorized, redacted file to one retained center
// event. The signature attests to the reference, not the source's claims.
type SourceRef struct {
	Kind      string `json:"kind"`
	SourceID  string `json:"source_id"`
	CaseID    string `json:"case_id"`
	EventID   string `json:"event_id"`
	Observed  int64  `json:"observed_unix_ms"`
	Collected int64  `json:"collected_unix_ms"`
	TimeBasis string `json:"time_basis"`
	Scope     string `json:"scope"`
	SHA256    string `json:"sha256"`
}

type Archive struct {
	Format      string      `json:"format"`
	KeyID       string      `json:"key_id"`
	Segments    []Segment   `json:"segments"`
	Sources     []SourceRef `json:"sources"`
	LateSources []int       `json:"late_source_indexes"`
	Distinct    int         `json:"distinct_event_ids"`
	Duplicates  int         `json:"duplicate_occurrences"`
	Conflicts   []string    `json:"conflicting_event_ids"`
}

type Manifest struct {
	Archive   Archive `json:"archive"`
	Signature string  `json:"signature"`
}

var (
	errManifest = errors.New("invalid or untrusted case manifest")
	errSegments = errors.New("missing, repeated, reordered or inconsistent case segments")
	errSource   = errors.New("invalid source reference, file digest or retained event binding")
)

// readExact rejects unrecognized fields, case aliases, duplicate keys,
// missing fields and extra JSON values. The limit is independent of the
// number of signed segments.
func readExact(r io.Reader, dst any) error {
	raw, err := io.ReadAll(io.LimitReader(r, MaxBundleBytes+1))
	if err != nil || len(raw) > MaxBundleBytes || !utf8.Valid(raw) || canonical.ValidateUniqueJSONKeys(raw) != nil || json.Unmarshal(raw, dst) != nil {
		return errManifest
	}
	var obj any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&obj) != nil {
		return errManifest
	}
	got, err := canonical.Marshal(obj)
	if err != nil {
		return errManifest
	}
	want, err := canonical.Marshal(dst)
	if err != nil || !bytes.Equal(got, want) {
		return errManifest
	}
	return nil
}

func ReadSources(r io.Reader) ([]SourceRef, error) {
	var refs []SourceRef
	if readExact(r, &refs) != nil || len(refs) == 0 || len(refs) > MaxSources {
		return nil, errSource
	}
	return refs, nil
}

// ArchiveInputs opens one bounded input at a time. Callers supply the
// paths independently. No filename from a manifest is ever opened.
type ArchiveInputs struct {
	Segments    int
	Segment     func(int) (io.ReadCloser, error)
	Attachments int
	Attachment  func(int) (io.ReadCloser, error)
}

func (in ArchiveInputs) build(public ed25519.PublicKey, refs []SourceRef) (Archive, error) {
	var none Archive
	if len(public) != ed25519.PublicKeySize || in.Segments < 1 || in.Segments > MaxSegments || in.Segment == nil {
		return none, errSegments
	}
	if len(refs) > MaxSources || in.Attachments != len(refs) || in.Attachments > 0 && in.Attachment == nil {
		return none, errSource
	}
	archive := Archive{Format: manifestFormat, KeyID: digest(public), Sources: append([]SourceRef{}, refs...), LateSources: []int{}, Conflicts: []string{}}
	seen := map[string]bool{}
	cases := map[string]Case{}
	events := map[string]string{}
	occurrences := map[[2]string]bool{}
	remaining := MaxBundleBytes
	bound := map[[2]string]bool{}
	for i := 0; i < in.Segments; i++ {
		f, err := in.Segment(i)
		if err != nil {
			return none, errSegments
		}
		b, err := Verify(f, public)
		if f.Close() != nil || err != nil || seen[b.Digest] {
			return none, errSegments
		}
		seen[b.Digest] = true
		s := b.Snapshot
		if prior, ok := cases[s.Case.ID]; ok && (prior.Created != s.Case.Created || prior.Anchor != s.Case.Anchor) {
			return none, errSegments
		}
		cases[s.Case.ID] = s.Case
		// Bound retained gap data even if every individual segment fits.
		gaps, err := json.Marshal(s.Gaps)
		remaining -= len(gaps)
		if err != nil || remaining < 0 {
			return none, errManifest
		}
		archive.Segments = append(archive.Segments, Segment{Case: s.Case, Format: b.Format, Digest: b.Digest, Stages: Coverage(s).Stages, Handoffs: len(s.Edges), Gaps: s.Gaps})
		for _, fact := range slices.Concat(s.Facts, s.Related) {
			raw, err := canonical.Marshal(fact)
			if err != nil {
				return none, errSegments
			}
			sum := digest(raw)
			occurrence := [2]string{fact.ID, sum}
			if occurrences[occurrence] {
				archive.Duplicates++
			}
			occurrences[occurrence] = true
			if prior, ok := events[fact.ID]; !ok {
				events[fact.ID] = sum
			} else if prior != "" && prior != sum {
				archive.Conflicts = append(archive.Conflicts, fact.ID)
				events[fact.ID] = ""
			}
			bound[[2]string{s.Case.ID, fact.ID}] = true
		}
	}
	archive.Distinct = len(events)
	unique := map[SourceRef]bool{}
	for i, ref := range refs {
		if !ValidID(ref.SourceID) || !bound[[2]string{ref.CaseID, ref.EventID}] || events[ref.EventID] == "" || unique[ref] ||
			!slices.Contains([]string{"external_observation", "ai_summary", "trial_report", "sample_analysis", "sample_digest"}, ref.Kind) ||
			ref.Observed < 1 || ref.Collected < ref.Observed || (ref.TimeBasis != "source_utc" && ref.TimeBasis != "center_utc") ||
			ref.Scope != "authorized_redacted" && ref.Scope != "synthetic" {
			return none, errSource
		}
		unique[ref] = true
		if opened := cases[ref.CaseID].Created; ref.Observed <= opened && ref.Collected > opened {
			archive.LateSources = append(archive.LateSources, i)
		}
		f, err := in.Attachment(i)
		if err != nil {
			return none, errSource
		}
		raw, err := io.ReadAll(io.LimitReader(f, MaxBundleBytes+1))
		if f.Close() != nil || err != nil || len(raw) == 0 || len(raw) > MaxBundleBytes || digest(raw) != ref.SHA256 || !ref.matches(raw) {
			return none, errSource
		}
	}
	return archive, nil
}

// A reference is a signer's assertion. Check explicit identifiers when
// present and never promote an external observation to a center handoff.
func (ref SourceRef) matches(raw []byte) bool {
	if !utf8.Valid(raw) || canonical.ValidateUniqueJSONKeys(raw) != nil {
		return false
	}
	if ref.Kind == "sample_analysis" {
		report, err := ParseAnalysis(raw)
		return err == nil && report.Case == ref.CaseID && report.Event == ref.EventID && report.Analyst == ref.SourceID && report.At == ref.Observed
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil || len(obj) == 0 {
		return false
	}
	for name, want := range map[string]string{"case_id": ref.CaseID, "event_id": ref.EventID, "source_id": ref.SourceID} {
		if value, ok := obj[name]; ok {
			var got string
			if json.Unmarshal(value, &got) != nil || got != want {
				return false
			}
		}
	}
	if ref.Kind == "sample_digest" {
		var sum string
		if json.Unmarshal(obj["sample_sha256"], &sum) != nil || len(sum) != 64 || obj["event_id"] == nil {
			return false
		}
		h, err := hex.DecodeString(sum)
		return err == nil && hex.EncodeToString(h) == sum
	}
	return true
}

// SignManifest verifies the original signatures before signing the ordered
// index with a distinct signing domain. No source can create a handoff.
func SignManifest(in ArchiveInputs, refs []SourceRef, public ed25519.PublicKey, private ed25519.PrivateKey) (Manifest, error) {
	if len(private) != ed25519.PrivateKeySize || !bytes.Equal(private.Public().(ed25519.PublicKey), public) {
		return Manifest{}, errManifest
	}
	a, err := in.build(public, refs)
	if err != nil {
		return Manifest{}, err
	}
	raw, err := canonical.Marshal(a)
	if err != nil {
		return Manifest{}, errManifest
	}
	m := Manifest{Archive: a, Signature: hex.EncodeToString(ed25519.Sign(private, append([]byte(manifestDomain), raw...)))}
	encoded, err := json.Marshal(m)
	if err != nil || len(encoded) > MaxBundleBytes {
		return Manifest{}, errManifest
	}
	return m, nil
}

func VerifyManifest(r io.Reader, in ArchiveInputs, public ed25519.PublicKey) (Archive, error) {
	var m Manifest
	if len(public) != ed25519.PublicKeySize || readExact(r, &m) != nil || m.Archive.Format != manifestFormat || m.Archive.KeyID != digest(public) {
		return Archive{}, errManifest
	}
	body, err := canonical.Marshal(m.Archive)
	sig, e := hex.DecodeString(m.Signature)
	if err != nil || e != nil || !ed25519.Verify(public, append([]byte(manifestDomain), body...), sig) {
		return Archive{}, errManifest
	}
	if len(m.Archive.Segments) != in.Segments {
		return Archive{}, errSegments
	}
	rebuilt, err := in.build(public, m.Archive.Sources)
	if err != nil {
		return Archive{}, err
	}
	check, err := canonical.Marshal(rebuilt)
	if err != nil || !bytes.Equal(check, body) {
		return Archive{}, errSegments
	}
	return rebuilt, nil
}
