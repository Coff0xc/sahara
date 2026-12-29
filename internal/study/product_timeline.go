package study

import (
	"encoding/json"
	"errors"
	"fmt"
)

// TimelineTrial reuses the paired-product scorer and the existing analyst
// packets. Account ownership and elapsed time are checked by the caller.
// Local results never count as independently attested human observations.
type TimelineTrial struct {
	plan   productPlan
	truth  productTruth
	cards  []TimelineCard
	proofs map[string][]byte
}

type TimelineCard struct {
	Build  string      `json:"build"`
	Pair   [2]string   `json:"pair"`
	Events []CaseEvent `json:"events"`
}

type TimelineAnswer struct {
	Seat    int    `json:"seat"`
	Order   int    `json:"order"`
	Attempt string `json:"attempt"`
	Answer  string `json:"answer"`
	Elapsed int    `json:"elapsed_ms"`
}

func (t *TimelineTrial) proof(data []byte) string {
	key := behaviorDigest(data)
	t.proofs[key] = data
	return key
}

func NewTimelineTrial(id, version, manifest string, seats int) (*TimelineTrial, error) {
	if seats < 2 || seats > 64 || seats%2 != 0 || !behaviorPin(manifest) || !productVersion.MatchString(version) || !ValidReference(id) {
		return nil, errors.New("invalid timeline allocation")
	}
	t := &TimelineTrial{proofs: map[string][]byte{}}
	p := &t.plan
	p.Source, p.Version, p.Limit = "synthetic", 1, 120000
	p.Goal = &ProductGoal{MinimumPairs: seats, MinimumReduction: 0.25}
	p.Hardware = t.proof([]byte("local console, hardware unverified/" + id))
	p.Authorization = t.proof([]byte("synthetic exercises only/" + id))
	for _, mode := range []string{"timeline", "timeline-guided"} {
		p.Products = append(p.Products, productBuild{mode, version, t.proof([]byte(mode + "/" + manifest))})
	}
	task := productTask{ID: "handoff", Protocol: "combined", Rubric: t.proof([]byte("same verified task / independent admissions / unknown, v1"))}
	for _, c := range []struct {
		index        int
		a, b, answer string
	}{{0, "H1", "M1", "linked"}, {3, "H3", "S7", "separate"}} {
		card := TimelineCard{Pair: [2]string{c.a, c.b}, Events: casePool[c.index].events}
		data, err := json.Marshal(card)
		if err != nil {
			return nil, err
		}
		task.Cases = append(task.Cases, t.proof(data))
		task.Answers = append(task.Answers, c.answer)
		t.cards = append(t.cards, card)
	}
	t.truth = productTruth{Adjudicator: id, Tasks: []productTask{task}}
	for i := range seats {
		seat := behaviorDigest([]byte(fmt.Sprintf("%s/%d", id, i)))[:32]
		p.Seats = append(p.Seats, productSeat{seat, task.ID, p.Products[i%2].Product})
	}
	return t, nil
}

func (t *TimelineTrial) Limit() int { return t.plan.Limit }

func (t *TimelineTrial) Card(seat, order int) TimelineCard {
	card := t.cards[order-1]
	card.Build = t.plan.Products[(seat+order)%2].Product
	return card
}

// Register first with no observations. Evaluation re-derives the same
// commitments and treats each distinct attempt as exactly one observation.
func (t *TimelineTrial) Compare(observations []TimelineAnswer, register bool) (ProductComparison, error) {
	labels, err := json.Marshal(t.truth)
	if err != nil {
		return ProductComparison{}, err
	}
	t.plan.Truth = behaviorDigest(labels)
	raw, err := json.Marshal(t.plan)
	if err != nil {
		return ProductComparison{}, err
	}
	verify := func(pin string) (bool, error) {
		return t.proofs[pin] != nil && behaviorDigest(t.proofs[pin]) == pin, nil
	}
	if register {
		return RegisterProducts(raw, labels, verify)
	}
	pin := behaviorDigest(raw)
	enrollment := productEnrollment{Plan: pin, Source: t.plan.Source}
	for _, seat := range t.plan.Seats {
		enrollment.Register = append(enrollment.Register, productConsent{Investigator: seat.Investigator, Proof: t.proof([]byte("synthetic-seat/" + seat.Investigator))})
	}
	responses := productResponses{Plan: pin, Source: t.plan.Source, Rows: []productObservation{}}
	attempts := map[string]bool{}
	for _, row := range observations {
		if row.Seat < 1 || row.Seat > len(t.plan.Seats) || row.Order < 1 || row.Order > 2 || row.Attempt == "" || attempts[row.Attempt] {
			return ProductComparison{}, errors.New("invalid timeline attempt")
		}
		attempts[row.Attempt] = true
		seat := t.plan.Seats[row.Seat-1]
		proof, err := json.Marshal(row)
		if err != nil {
			return ProductComparison{}, err
		}
		o := productObservation{Investigator: seat.Investigator, Task: seat.Task, Order: row.Order, Build: t.plan.Products[(row.Seat+row.Order)%2], Hardware: t.plan.Hardware,
			Case: t.truth.Tasks[0].Cases[row.Order-1], Status: "completed", Answer: row.Answer, Elapsed: row.Elapsed, Evidence: t.proof(proof)}
		if row.Answer == "" {
			o.Status = "failed"
		}
		responses.Rows = append(responses.Rows, o)
	}
	roster, err := json.Marshal(enrollment)
	if err != nil {
		return ProductComparison{}, err
	}
	answers, err := json.Marshal(responses)
	if err != nil {
		return ProductComparison{}, err
	}
	return CompareProducts(raw, labels, roster, answers, pin, verify)
}
