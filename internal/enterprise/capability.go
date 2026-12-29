package enterprise

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/evalscore"
)

const CapabilityFormat = "sahara-capability-v1"

var ErrCapability = errors.New("invalid capability frame or outcome")
var capabilityLines = [2]string{"purchase-review", "artifact-search"}

type CapabilityOperation struct {
	Template string `json:"template"`
	Protocol string `json:"protocol"`
	Step     string `json:"step"`
	Parent   string `json:"after,omitempty"`
}
type CapabilityCase struct {
	Template string `json:"template"`
	Variant  string `json:"variant"`
	Expected string `json:"expected"`
	Actual   string `json:"actual"`
	Receipts int    `json:"receipts"`
	Passed   bool   `json:"passed"`
}

func CapabilityOperations() []CapabilityOperation {
	ops := make([]CapabilityOperation, 0, len(reviewRoles))
	for name, role := range reviewRoles {
		ops = append(ops, CapabilityOperation{role.template, role.protocol, name, role.prior})
	}
	slices.SortFunc(ops, func(a, b CapabilityOperation) int {
		if a.Template != b.Template {
			return strings.Compare(a.Template, b.Template)
		}
		return reviewRoles[a.Step].position - reviewRoles[b.Step].position
	})
	return ops
}

// Exercise the real E25 clock and E26 read chain at a known synthetic
// revision. This does not start any client or contact a reference system.
func CapabilityCases() ([]CapabilityCase, error) {
	b := Binding{"synthetic", "lab", "capability", "lab"}
	p, err := CompileCalendar(b, SyntheticCalendar(b))
	if err != nil {
		return nil, err
	}
	at := time.Date(2027, 2, 22, 14, 0, 0, 0, time.UTC)
	var results []CapabilityCase
	for _, line := range capabilityLines {
		rev, ok := p.At(line, at, at)
		if !ok {
			return nil, ErrCapability
		}
		var original []ReviewRead
		for _, op := range CapabilityOperations() {
			if op.Template != line {
				continue
			}
			parent := ""
			if op.Parent != "" {
				parent = "evt-" + op.Parent
			}
			original = append(original, ReviewRead{ID: "evt-" + op.Step, Template: line, Object: rev.ObjectID, Revision: rev.Revision, Edition: rev.Edition, Digest: rev.SHA256, Step: op.Step, Protocol: op.Protocol, Parent: parent, Outcome: "ok", Observed: at, Received: at})
		}
		if len(original) < 3 {
			return nil, ErrCapability
		}
		for _, variant := range []string{"consistent", "denied", "missing_origin", "old_revision", "withdrawn", "late"} {
			events := slices.Clone(original)
			expected, receipts, step := "synthetic_receipt", 1, events[len(events)-1].Step
			switch variant {
			case "denied":
				events[1].Outcome = "denied"
				expected, receipts, step = "denied", 0, events[1].Step
			case "missing_origin":
				events[1].Parent = "evt-absent"
				expected, receipts, step = "missing_origin", 0, events[1].Step
			case "old_revision":
				events[1].Revision++
				expected, receipts, step = "revision_conflict", 0, events[1].Step
			case "withdrawn":
				events[0].Removed = at.Add(time.Second)
				expected, receipts, step = "origin_removed", 0, events[0].Step
			case "late":
				events[0].Received = at.Add(2 * time.Minute)
				expected, receipts, step = "missing_origin", 0, events[1].Step
			}
			run := func(t time.Time) (ReviewResult, error) {
				return ReviewChain(b, p, ReviewBatch{Format: "sahara-synthetic-review-v1", Package: p.SHA256, Watermark: t, Events: events})
			}
			got, err := run(at.Add(time.Minute))
			if err != nil {
				return nil, err
			}
			row := CapabilityCase{Template: line, Variant: variant, Expected: expected, Receipts: got.Receipts}
			matched := true
			for _, r := range got.Rows {
				if r.Step == step {
					row.Actual = r.State
				}
				if variant == "consistent" && (r.RevisionSHA != rev.SHA256 || r.Object != rev.ObjectID || r.Root != original[0].ID) {
					matched = false
				}
			}
			if variant == "late" {
				restored, err := run(at.Add(2 * time.Minute))
				if err != nil {
					return nil, err
				}
				matched = restored.Receipts == 1 && restored.Unresolved == 0
			}
			row.Passed = matched && row.Actual == expected && row.Receipts == receipts
			results = append(results, row)
		}
	}
	return results, nil
}

// The organizer retains Frame. The reviewer receives only a single Sheet
// with neutral tasks and no source identity, comparison target or answer.
type CapabilityPair struct {
	Ticket    string `json:"ticket"`
	Slot      int    `json:"slot"`
	Template  string `json:"template"`
	Reference string `json:"reference_position"`
}
type CapabilityFrame struct {
	Format  string           `json:"format"`
	Catalog string           `json:"catalog_sha256"`
	PerLine int              `json:"per_line"`
	Pairs   []CapabilityPair `json:"pairs"`
}
type CapabilitySheet struct {
	Ticket    string    `json:"ticket"`
	Slot      int       `json:"slot"`
	Task      string    `json:"task"`
	Positions [2]string `json:"positions"`
}
type CapabilityVote struct {
	Ticket     string `json:"ticket"`
	Slot       int    `json:"slot"`
	Choice     string `json:"choice"`
	Completion string `json:"completion"`
}

func FreezeCapability(catalog string, n int) (CapabilityFrame, string, error) {
	if !calendarDigest(catalog) || n < 2 || n > 200 {
		return CapabilityFrame{}, "", ErrCapability
	}
	f := CapabilityFrame{Format: CapabilityFormat, Catalog: catalog, PerLine: n}
	for _, line := range capabilityLines {
		coin, err := rand.Int(rand.Reader, big.NewInt(2))
		if err != nil {
			return CapabilityFrame{}, "", err
		}
		for i := 0; i < n; i++ {
			var token [16]byte
			if _, err := rand.Read(token[:]); err != nil {
				return CapabilityFrame{}, "", err
			}
			ref := "first"
			if (i+int(coin.Int64()))%2 != 0 {
				ref = "second"
			}
			f.Pairs = append(f.Pairs, CapabilityPair{Ticket: hex.EncodeToString(token[:]), Template: line, Reference: ref})
		}
	}
	for i := len(f.Pairs) - 1; i > 0; i-- {
		pick, err := rand.Int(rand.Reader, big.NewInt(int64(i+1)))
		if err != nil {
			return CapabilityFrame{}, "", err
		}
		j := int(pick.Int64())
		f.Pairs[i], f.Pairs[j] = f.Pairs[j], f.Pairs[i]
	}
	for i := range f.Pairs {
		f.Pairs[i].Slot = i + 1
	}
	return f, digest(f), nil
}

func (f CapabilityFrame) Verify(catalog, pin string) error {
	if f.Format != CapabilityFormat || !calendarDigest(catalog) || f.Catalog != catalog || f.PerLine < 2 || f.PerLine > 200 || len(f.Pairs) != 2*f.PerLine || digest(f) != pin {
		return ErrCapability
	}
	seen := map[string]bool{}
	counts := map[string]int{}
	first := map[string]int{}
	for i, p := range f.Pairs {
		decoded, err := hex.DecodeString(p.Ticket)
		if err != nil || len(decoded) != 16 || p.Ticket != strings.ToLower(p.Ticket) || seen[p.Ticket] || p.Slot != i+1 ||
			!slices.Contains(capabilityLines[:], p.Template) || p.Reference != "first" && p.Reference != "second" {
			return ErrCapability
		}
		counts[p.Template]++
		if p.Reference == "first" {
			first[p.Template]++
		}
		seen[p.Ticket] = true
	}
	for _, line := range capabilityLines {
		if counts[line] != f.PerLine || first[line] < f.PerLine/2 || first[line] > (f.PerLine+1)/2 {
			return ErrCapability
		}
	}
	return nil
}

func (f CapabilityFrame) Sheet(catalog, pin string, slot int) (CapabilitySheet, error) {
	if f.Verify(catalog, pin) != nil || slot < 1 || slot > len(f.Pairs) {
		return CapabilitySheet{}, ErrCapability
	}
	p := f.Pairs[slot-1]
	return CapabilitySheet{p.Ticket, p.Slot, capabilityTask(p.Template, "zh"), [2]string{"A", "B"}}, nil
}

func capabilityTask(template, language string) string {
	if language == "en" {
		if template == "artifact-search" {
			return "Check the manifest, revision and review status in both records."
		}
		return "Check the approval, inventory, budget and review status of the same order."
	}
	if template == "artifact-search" {
		return "在两份记录中核对制品清单、修订及复核状态"
	}
	return "核对同一订单的审批、库存、预算和复核状态"
}

type CapabilityStats struct {
	Template       string          `json:"template"`
	Assigned       int             `json:"assigned"`
	Missing        int             `json:"missing"`
	Unknown        int             `json:"unknown"`
	Abandoned      int             `json:"abandoned"`
	FirstPosition  int             `json:"first_reference_assigned"`
	SecondPosition int             `json:"second_reference_assigned"`
	Accuracy       *evalscore.Rate `json:"accuracy_decided"`
	Completion     *evalscore.Rate `json:"both_completed"`
	UnknownRate    *evalscore.Rate `json:"unknown_of_returned"`
	AbandonedRate  *evalscore.Rate `json:"abandoned_of_returned"`
	FirstRate      *evalscore.Rate `json:"accuracy_first_reference"`
	SecondRate     *evalscore.Rate `json:"accuracy_second_reference"`
	OrderGap       *float64        `json:"first_minus_second"`
}
type CapabilityReview struct {
	Pin                          string            `json:"frame_sha256"`
	Source                       string            `json:"source"`
	FieldAuthorized              bool              `json:"field_authorized"`
	VerifiedReference            bool              `json:"verified_reference"`
	VerifiedIndependentReviewers int               `json:"verified_independent_reviewers"`
	Equivalent                   bool              `json:"equivalence_established"`
	Lines                        []CapabilityStats `json:"lines"`
}

func capabilityRate(success, total int) *evalscore.Rate {
	if total == 0 {
		return nil
	}
	return &evalscore.Rate{Numerator: success, Denominator: total, Estimate: float64(success) / float64(total), Wilson95: evalscore.Wilson95(success, total)}
}

func (f CapabilityFrame) Score(catalog, pin string, votes []CapabilityVote) (CapabilityReview, error) {
	var bad CapabilityReview
	if f.Verify(catalog, pin) != nil || len(votes) > len(f.Pairs) {
		return bad, ErrCapability
	}
	bySlot := map[int]CapabilityVote{}
	for _, v := range votes {
		if v.Slot < 1 || v.Slot > len(f.Pairs) || bySlot[v.Slot].Slot != 0 || f.Pairs[v.Slot-1].Ticket != v.Ticket ||
			!slices.Contains([]string{"first", "second", "unknown", "abandoned"}, v.Choice) ||
			!slices.Contains([]string{"both", "first", "second", "neither"}, v.Completion) ||
			v.Choice == "abandoned" && v.Completion == "both" {
			return bad, ErrCapability
		}
		bySlot[v.Slot] = v
	}
	out := CapabilityReview{Pin: pin, Source: "synthetic"}
	for _, line := range capabilityLines {
		out.Lines = append(out.Lines, summarizeCapability(line, f.Pairs, bySlot))
	}
	return out, nil
}

// Caller validates the complete frame and all votes before selecting a
// pre-registered language block. Missing slots remain in its denominator.
func summarizeCapability(line string, pairs []CapabilityPair, bySlot map[int]CapabilityVote) CapabilityStats {
	s := CapabilityStats{Template: line}
	correct, decided := map[string]int{}, map[string]int{}
	completed := 0
	for _, p := range pairs {
		if p.Template != line {
			continue
		}
		s.Assigned++
		if p.Reference == "first" {
			s.FirstPosition++
		} else {
			s.SecondPosition++
		}
		v, ok := bySlot[p.Slot]
		if !ok {
			s.Missing++
			continue
		}
		if v.Completion == "both" {
			completed++
		}
		switch v.Choice {
		case "abandoned":
			s.Abandoned++
		case "unknown":
			s.Unknown++
		default:
			decided[p.Reference]++
			if v.Choice == p.Reference {
				correct[p.Reference]++
			}
		}
	}
	s.Accuracy = capabilityRate(correct["first"]+correct["second"], decided["first"]+decided["second"])
	s.Completion = capabilityRate(completed, s.Assigned)
	s.UnknownRate = capabilityRate(s.Unknown, s.Assigned-s.Missing)
	s.AbandonedRate = capabilityRate(s.Abandoned, s.Assigned-s.Missing)
	s.FirstRate = capabilityRate(correct["first"], decided["first"])
	s.SecondRate = capabilityRate(correct["second"], decided["second"])
	if s.FirstRate != nil && s.SecondRate != nil {
		delta := s.FirstRate.Estimate - s.SecondRate.Estimate
		s.OrderGap = &delta
	}
	return s
}
