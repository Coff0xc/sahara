package study

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math/rand/v2"
	"slices"

	"github.com/Coff0xc/sahara/internal/canonical"
)

const (
	MaxAgreementFrameBytes  = 16 << 20
	MaxAgreementReviewBytes = 32 << 20
	maxAgreementRows        = 100000
)

var agreementBands = [6]string{"low", "medium", "high", "critical", "unknown", "not_analyzed"}
var errAgreementFrame = errors.New("invalid severity sampling frame")
var errAgreementReviews = errors.New("invalid or unregistered severity review")

// FrozenAgreement owns the organizer's private sample and model assignments.
// It is deliberately opaque to prevent a participant packet from carrying
// strata, predictions, reviewer assignments or the seed.
type FrozenAgreement struct {
	frame    agreementFrame
	digest   string
	drawn    []string
	selected map[string]int
}

type agreementFrame struct {
	Version         int                `json:"version"`
	Unit            string             `json:"unit"`
	Source          string             `json:"source"`
	Predictor       string             `json:"predictor"`
	PredictorSHA256 string             `json:"predictor_sha256"`
	RubricSHA256    string             `json:"rubric_sha256"`
	Design          string             `json:"design"`
	Seed            string             `json:"seed"`
	Reviewers       []string           `json:"reviewers"`
	Strata          []agreementStratum `json:"strata"`
	Roster          []agreementMember  `json:"roster"`
}
type agreementStratum struct {
	Band       string `json:"band"`
	Population *int   `json:"population"`
	Draw       int    `json:"draw"`
}
type agreementMember struct {
	Unit       string `json:"unit"`
	Ref        string `json:"ref"`
	Prediction string `json:"prediction"`
}
type agreementReview struct {
	Frame            string `json:"frame_sha256"`
	Unit             string `json:"unit"`
	Reviewer         string `json:"reviewer"`
	Ref              string `json:"ref"`
	Severity         string `json:"severity"`
	IndependentBlind bool   `json:"independent_blind"`
}

type AgreementPacket struct {
	Version     int      `json:"version"`
	FrameSHA256 string   `json:"frame_sha256"`
	Unit        string   `json:"unit"`
	Items       []string `json:"items"`
}

func (p *FrozenAgreement) Packet() AgreementPacket {
	return AgreementPacket{Version: 1, FrameSHA256: p.digest, Unit: p.frame.Unit, Items: slices.Clone(p.drawn)}
}

func agreementDigest(s string) bool {
	if len(s) != sha256.Size*2 {
		return false
	}
	b, err := hex.DecodeString(s)
	return err == nil && hex.EncodeToString(b) == s
}

func agreementFields(raw []byte, names ...string) bool {
	fields, err := evidenceObject(raw)
	if err != nil || len(fields) != len(names) {
		return false
	}
	for _, name := range names {
		v, ok := fields[name]
		if !ok || name != "population" && bytes.Equal(v, []byte("null")) {
			return false
		}
	}
	return true
}

func decodeAgreementFrame(raw []byte) (agreementFrame, error) {
	var f agreementFrame
	if canonical.ValidateUniqueJSONKeys(raw) != nil || !agreementFields(raw, "version", "source", "unit", "predictor", "predictor_sha256", "rubric_sha256", "design", "seed", "reviewers", "strata", "roster") {
		return f, errAgreementFrame
	}
	var nested struct {
		Strata []json.RawMessage `json:"strata"`
		Roster []json.RawMessage `json:"roster"`
	}
	if json.Unmarshal(raw, &nested) != nil || len(nested.Strata) != len(agreementBands) || len(nested.Roster) == 0 || len(nested.Roster) > maxAgreementRows {
		return f, errAgreementFrame
	}
	for _, v := range nested.Strata {
		if !agreementFields(v, "band", "population", "draw") {
			return f, errAgreementFrame
		}
	}
	for _, v := range nested.Roster {
		if !agreementFields(v, "ref", "unit", "prediction") {
			return f, errAgreementFrame
		}
	}
	if json.Unmarshal(raw, &f) != nil || f.Version != 1 || (f.Unit != "event" && f.Unit != "session") || (f.Predictor != "rule" && f.Predictor != "model") ||
		(f.Source != "fixture" && f.Source != "deidentified") || (f.Design != "stratified_random" && f.Design != "observed_only") ||
		!agreementDigest(f.Seed) || !agreementDigest(f.PredictorSHA256) || !agreementDigest(f.RubricSHA256) || len(f.Reviewers) != 3 {
		return f, errAgreementFrame
	}
	return f, nil
}

func shuffleAgreement(items []string, seed, domain string) {
	// Sorting before every shuffle makes the draw independent of file order
	// and ensures the presentation permutation starts without stratum blocks.
	slices.Sort(items)
	key := sha256.Sum256([]byte("sahara-agreement-v1/" + domain + "/" + seed))
	rng := rand.New(rand.NewChaCha8(key))
	rng.Shuffle(len(items), func(i, j int) { items[i], items[j] = items[j], items[i] })
}

// FreezeAgreement binds the exact frame bytes. The complete probability frame
// must include all six strata, including explicit zero counts. Historical
// selections can instead be scored descriptively with unknown denominators.
func FreezeAgreement(r io.Reader) (*FrozenAgreement, error) {
	if r == nil {
		return nil, errAgreementFrame
	}
	raw, err := io.ReadAll(io.LimitReader(r, MaxAgreementFrameBytes+1))
	if err != nil || len(raw) > MaxAgreementFrameBytes {
		return nil, errAgreementFrame
	}
	f, err := decodeAgreementFrame(raw)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, id := range f.Reviewers {
		if !ValidReference(id) || seen[id] {
			return nil, errAgreementFrame
		}
		seen[id] = true
	}
	var strata [6][]string
	for _, row := range f.Roster {
		idx := slices.Index(agreementBands[:], row.Prediction)
		if row.Unit != f.Unit || !ValidReference(row.Ref) || seen[row.Ref] || idx < 0 {
			return nil, errAgreementFrame
		}
		seen[row.Ref] = true
		strata[idx] = append(strata[idx], row.Ref)
	}
	sum := sha256.Sum256(raw)
	p := &FrozenAgreement{digest: hex.EncodeToString(sum[:]), selected: map[string]int{}}
	for band, s := range f.Strata {
		members := strata[band]
		if s.Band != agreementBands[band] || s.Draw < 0 || s.Draw > len(members) || s.Population != nil && (*s.Population < s.Draw || *s.Population > 100_000_000) {
			return nil, errAgreementFrame
		}
		if f.Design == "stratified_random" {
			if s.Population == nil || *s.Population != len(members) {
				return nil, errAgreementFrame
			}
			shuffleAgreement(members, f.Seed, "draw/"+s.Band)
		} else if len(members) != s.Draw {
			return nil, errAgreementFrame
		}
		for _, ref := range members[:s.Draw] {
			p.selected[ref] = band
			p.drawn = append(p.drawn, ref)
		}
	}
	if len(p.drawn) == 0 {
		return nil, errAgreementFrame
	}
	shuffleAgreement(p.drawn, f.Seed, "packet")
	f.Roster = nil
	p.frame = f
	return p, nil
}

type agreementVote struct {
	class       int
	independent bool
}
type agreementBallots [3]map[string]agreementVote

func (p *FrozenAgreement) reviews(expected string, readers [3]io.Reader) (agreementBallots, error) {
	var votes agreementBallots
	if p == nil || p.digest == "" || p.digest != expected {
		return votes, errors.New("severity frame differs from registration")
	}
	for index, r := range readers {
		if r == nil {
			return votes, errAgreementReviews
		}
		votes[index] = map[string]agreementVote{}
		limited := &io.LimitedReader{R: r, N: MaxAgreementReviewBytes + 1}
		scan := bufio.NewScanner(limited)
		scan.Buffer(make([]byte, 2048), 2048)
		for scan.Scan() {
			var ballot agreementReview
			b := scan.Bytes()
			if canonical.ValidateUniqueJSONKeys(b) != nil || !agreementFields(b, "frame_sha256", "unit", "reviewer", "ref", "severity", "independent_blind") || json.Unmarshal(b, &ballot) != nil {
				return votes, errAgreementReviews
			}
			severity := slices.Index(agreementBands[:5], ballot.Severity)
			_, sampled := p.selected[ballot.Ref]
			_, dup := votes[index][ballot.Ref]
			if !sampled || dup || severity < 0 || ballot.Frame != p.digest || ballot.Unit != p.frame.Unit || ballot.Reviewer != p.frame.Reviewers[index] {
				return votes, errAgreementReviews
			}
			votes[index][ballot.Ref] = agreementVote{severity, ballot.IndependentBlind}
		}
		if scan.Err() != nil || limited.N <= 0 {
			return votes, errAgreementReviews
		}
	}
	return votes, nil
}
