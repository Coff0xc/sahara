// Package casework defines the redacted case format and its offline verifier.
package casework

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/workflow"
	"github.com/google/uuid"
)

const (
	Format                  = "sahara-case-v1"
	BusinessFormat          = "sahara-case-v2"
	CheckpointFormat        = "sahara-case-v3"
	RuleVersion             = "case-shadow-v1"
	MaxEvents               = 256
	MaxSessions             = 16
	MaxRevisions            = 64
	MaxBundleBytes          = 2 << 20
	signingDomain           = "sahara:case-bundle:v1\x00"
	businessSigningDomain   = "sahara:case-bundle:v2\x00"
	checkpointSigningDomain = "sahara:case-bundle:v3\x00"
)

type Case struct {
	ID       string `json:"case_id"`
	Anchor   string `json:"anchor_event_id"`
	Revision int    `json:"revision"`
	Created  int64  `json:"created_unix_ms"`
}

type Fact struct {
	ID              string         `json:"event_id"`
	Session         string         `json:"session_id"`
	Protocol        string         `json:"protocol"`
	Sequence        int            `json:"sequence"`
	Received        int64          `json:"received_unix_ms"`
	Action          string         `json:"action"`
	Stages          []string       `json:"stages"`
	Risk            string         `json:"permission_risk"`
	ScenarioVersion string         `json:"scenario_version"`
	RiskVersion     string         `json:"risk_rule_version"`
	Decision        string         `json:"decision"`
	Failure         string         `json:"failure"`
	Business        *BusinessProof `json:"business,omitempty"`
}

type Edge struct {
	Origin      string `json:"origin_event_id"`
	Destination string `json:"destination_event_id"`
}

type Gap struct {
	Code    string `json:"code"`
	Event   string `json:"event_id,omitempty"`
	Session string `json:"session_id,omitempty"`
}

type Review struct {
	ID           string `json:"operation_id"`
	Revision     int    `json:"revision"`
	At           int64  `json:"reviewed_unix_ms"`
	Action       string `json:"action"`
	Event        string `json:"event_id,omitempty"`
	Reason       string `json:"reason"`
	Withdraws    string `json:"withdraws,omitempty"`
	Decoy        string `json:"decoy_id,omitempty"`
	DecoyVersion int    `json:"decoy_version,omitempty"`
}

type Finding struct {
	Rule    string   `json:"rule"`
	Version string   `json:"version"`
	Result  string   `json:"result"`
	Support []string `json:"supporting_events"`
	Counter []string `json:"counterexample_events"`
}

type Snapshot struct {
	Case        Case                 `json:"case"`
	Facts       []Fact               `json:"facts"`
	Related     []Fact               `json:"reviewed_related_facts"`
	Edges       []Edge               `json:"verified_handoffs"`
	Gaps        []Gap                `json:"gaps"`
	Reviews     []Review             `json:"reviews"`
	Findings    []Finding            `json:"shadow_findings"`
	Checkpoints []BusinessCheckpoint `json:"business_checkpoints,omitempty"`
}

type Bundle struct {
	Format    string   `json:"format"`
	KeyID     string   `json:"key_id"`
	Snapshot  Snapshot `json:"snapshot"`
	Digest    string   `json:"snapshot_sha256"`
	Signature string   `json:"signature"`
}

func ValidID(raw string) bool {
	id, err := uuid.Parse(raw)
	return err == nil && id != uuid.Nil && id.String() == raw
}

func ProjectEvent(id, session, protocol string, sequence int, received int64, action string, signals []string) Fact {
	fact := Fact{ID: id, Session: session, Sequence: sequence, Received: received,
		Protocol: "unknown", Action: "other", Stages: []string{}, Risk: "unknown",
		ScenarioVersion: "unknown", RiskVersion: "unknown", Decision: "unknown", Failure: "unknown"}
	event := workflow.Event{EvidenceSource: "behavior_marker", Action: action}
	switch protocol {
	case "http", "ssh", "mcp":
		fact.Protocol = protocol
	}
	switch {
	case slices.Contains(signals, job.EntryDisplay):
		event.EvidenceSource, event.Action = "probe_entry", "entry_display"
	case slices.Contains(signals, job.EntryUnsampled):
		event.EvidenceSource, event.Action = "probe_entry", "entry_attempt"
		fact.Failure = "not_sampled"
	case action == job.Receipt:
		event.EvidenceSource = "event"
		fact.Protocol = "mcp"
	case job.Target(action):
		event.EvidenceSource = "event"
	default:
		event.Action = "other"
	}
	for _, signal := range append(job.DecisionSignals(), job.EntryDisplay, job.EntryUnsampled) {
		if slices.Contains(signals, signal) {
			event.Signals = append(event.Signals, signal)
		}
	}
	fact.Action, fact.Stages = event.Action, workflow.EventStages(event)
	return fact
}

// Evaluate recomputes a shadow finding from the retained server decision and
// successful handoff. Manually reviewed links never serve as proof.
func Evaluate(facts []Fact, edges []Edge, gaps []Gap) []Finding {
	finding := Finding{Rule: "verified-handoff-write-denied", Version: RuleVersion, Result: "not_matched",
		Support: []string{}, Counter: []string{}}
	index := make(map[string]Fact, len(facts))
	for _, fact := range facts {
		index[fact.ID] = fact
	}
	destination := make(map[string]Edge, len(edges))
	for _, edge := range edges {
		destination[index[edge.Destination].Session] = edge
	}
	for _, fact := range facts {
		if !slices.Contains(fact.Stages, workflow.Attempt) {
			continue
		}
		if fact.Decision == "read_only_action" || fact.Decision == "input_did_not_match" {
			finding.Counter = append(finding.Counter, fact.ID)
		}
		edge, joined := destination[fact.Session]
		redeemed := index[edge.Destination]
		if joined && redeemed.Sequence <= fact.Sequence && fact.Decision == "validated_write_denied" {
			finding.Result = "matched"
			for _, event := range []string{edge.Origin, edge.Destination, fact.ID} {
				if !slices.Contains(finding.Support, event) {
					finding.Support = append(finding.Support, event)
				}
			}
		}
	}
	if finding.Result != "matched" {
		for _, gap := range gaps {
			switch gap.Code {
			case "anchor_missing", "retained_session_missing", "sequence_missing",
				"handoff_origin_missing", "handoff_destination_missing", "graph_limit", "event_limit",
				"permission_decision_missing", "handoff_inconsistent":
				finding.Result = "insufficient_evidence"
			}
		}
	}
	return []Finding{finding}
}

func versionFor(snapshot Snapshot) (string, string) {
	if len(snapshot.Checkpoints) != 0 {
		return CheckpointFormat, checkpointSigningDomain
	}
	hasBusiness := func(fact Fact) bool { return fact.Business != nil }
	if slices.ContainsFunc(snapshot.Facts, hasBusiness) || slices.ContainsFunc(snapshot.Related, hasBusiness) {
		return BusinessFormat, businessSigningDomain
	}
	return Format, signingDomain
}

func Sign(snapshot Snapshot, private ed25519.PrivateKey) (Bundle, error) {
	if len(private) != ed25519.PrivateKeySize {
		return Bundle{}, errors.New("invalid case signing key")
	}
	if err := validate(snapshot); err != nil {
		return Bundle{}, err
	}
	raw, err := canonical.Marshal(snapshot)
	if err != nil {
		return Bundle{}, err
	}
	format, domain := versionFor(snapshot)
	bundle := Bundle{Format: format, KeyID: digest(private.Public().(ed25519.PublicKey)),
		Snapshot: snapshot, Digest: digest(raw)}
	bundle.Signature = hex.EncodeToString(ed25519.Sign(private, append([]byte(domain), raw...)))
	return bundle, nil
}

func Verify(reader io.Reader, public ed25519.PublicKey) (Bundle, error) {
	if len(public) != ed25519.PublicKeySize {
		return Bundle{}, errors.New("invalid trusted case verification key")
	}
	raw, err := io.ReadAll(io.LimitReader(reader, MaxBundleBytes+1))
	if err != nil {
		return Bundle{}, err
	}
	if len(raw) > MaxBundleBytes {
		return Bundle{}, errors.New("case bundle exceeds size limit")
	}
	if err := canonical.ValidateUniqueJSONKeys(raw); err != nil {
		return Bundle{}, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var bundle Bundle
	if err := decoder.Decode(&bundle); err != nil {
		return Bundle{}, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return Bundle{}, errors.New("unexpected data after case bundle")
	}
	var document any
	exact := json.NewDecoder(bytes.NewReader(raw))
	exact.UseNumber()
	if err := exact.Decode(&document); err != nil {
		return Bundle{}, err
	}
	canonicalDocument, err := canonical.Marshal(document)
	if err != nil {
		return Bundle{}, err
	}
	canonicalBundle, err := canonical.Marshal(bundle)
	if err != nil || !bytes.Equal(canonicalDocument, canonicalBundle) {
		return Bundle{}, errors.New("case bundle representation does not match its versioned format")
	}
	format, domain := versionFor(bundle.Snapshot)
	if bundle.Format != format || bundle.KeyID != digest(public) {
		return Bundle{}, errors.New("unknown case format or untrusted signing key")
	}
	body, err := canonical.Marshal(bundle.Snapshot)
	if err != nil {
		return Bundle{}, err
	}
	signature, err := hex.DecodeString(bundle.Signature)
	if err != nil || bundle.Digest != digest(body) || !ed25519.Verify(public, append([]byte(domain), body...), signature) {
		return Bundle{}, errors.New("case bundle signature or digest mismatch")
	}
	return bundle, validate(bundle.Snapshot)
}

func validate(snapshot Snapshot) error {
	record := snapshot.Case
	if !ValidID(record.ID) || !ValidID(record.Anchor) || record.Created < 1 ||
		record.Revision != len(snapshot.Reviews)+1 || len(snapshot.Reviews) > MaxRevisions ||
		len(snapshot.Facts) > MaxEvents || len(snapshot.Related) > MaxRevisions || len(snapshot.Edges) > MaxEvents || len(snapshot.Gaps) > MaxEvents*4 {
		return errors.New("case manifest bounds or header invalid")
	}
	facts := make(map[string]Fact, len(snapshot.Facts))
	gaps := make(map[Gap]bool, len(snapshot.Gaps))
	for _, gap := range snapshot.Gaps {
		gaps[gap] = true
	}
	for _, fact := range append(slices.Clone(snapshot.Facts), snapshot.Related...) {
		if !ValidID(fact.ID) || !ValidID(fact.Session) || fact.Sequence < 1 || fact.Received < 1 || facts[fact.ID].ID != "" {
			return errors.New("case has malformed or duplicate event references")
		}
		if fact.Business != nil && (!fact.Business.ValidAt(fact.Received) ||
			!slices.Contains([]string{"http", "ssh", "mcp"}, fact.Protocol) || fact.ScenarioVersion == "unknown") {
			return errors.New("case has a malformed retained business observation")
		}
		facts[fact.ID] = fact
	}
	if err := validateCheckpoints(snapshot.Facts, snapshot.Checkpoints); err != nil {
		return err
	}
	if facts[record.Anchor].ID == "" && !gaps[Gap{Code: "anchor_missing", Event: record.Anchor}] {
		return errors.New("case anchor is missing without a gap")
	}
	destinations := make(map[string]bool, len(snapshot.Edges))
	for _, edge := range snapshot.Edges {
		from, to := facts[edge.Origin], facts[edge.Destination]
		if from.ID == "" || to.ID == "" || from.Session == to.Session || destinations[to.Session] ||
			!slices.Contains(from.Stages, workflow.Issuance) || !slices.Contains(to.Stages, workflow.Redemption) {
			return errors.New("case handoff edges contain inconsistent references")
		}
		destinations[to.Session] = true
	}
	reviews := make(map[string]Review, len(snapshot.Reviews))
	withdrawn := make(map[string]bool)
	for index, review := range snapshot.Reviews {
		if !ValidID(review.ID) || reviews[review.ID].ID != "" || review.Revision != index+2 || review.At < 1 {
			return errors.New("case review history is inconsistent")
		}
		switch review.Action {
		case "associate", "revoke_decoy":
			if !ValidID(review.Event) || (facts[review.Event].ID == "" && !gaps[Gap{Code: "review_evidence_unavailable", Event: review.Event}]) {
				return errors.New("case review is missing its evidence reference")
			}
			if review.Action == "revoke_decoy" && (!ValidID(review.Decoy) || review.DecoyVersion < 1) {
				return errors.New("case disposition is missing its target or confirmed version")
			}
		case "withdraw":
			if reviews[review.Withdraws].Action != "associate" || withdrawn[review.Withdraws] {
				return errors.New("case withdrawal is missing its original association")
			}
			withdrawn[review.Withdraws] = true
		default:
			return errors.New("unknown case review action")
		}
		reviews[review.ID] = review
	}
	related := make(map[string]bool, len(snapshot.Reviews))
	for _, review := range snapshot.Reviews {
		if review.Action == "associate" && !withdrawn[review.ID] {
			related[review.Event] = true
		}
	}
	for _, fact := range snapshot.Related {
		if !related[fact.ID] {
			return errors.New("case contains an unapproved related fact")
		}
	}
	expected, err := canonical.Marshal(Evaluate(snapshot.Facts, snapshot.Edges, snapshot.Gaps))
	if err != nil {
		return err
	}
	actual, err := canonical.Marshal(snapshot.Findings)
	if err != nil {
		return err
	}
	if !bytes.Equal(expected, actual) {
		return errors.New("case shadow findings do not match retained evidence")
	}
	return nil
}

func digest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func ReadKey(path string, size int) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, int64(size*2+3)))
	if err != nil {
		return nil, err
	}
	key, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(key) != size {
		return nil, fmt.Errorf("case key must contain exactly %d bytes in hexadecimal", size)
	}
	return key, nil
}
