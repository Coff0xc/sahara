package study

import (
	"encoding/json"
	"math/bits"
	"slices"
	"sort"
)

type BehaviorInventory struct {
	Registered int `json:"registered"`
	Complete   int `json:"complete"`
	Missing    int `json:"missing"`
	Incomplete int `json:"incomplete"`
	Withdrawn  int `json:"withdrawn"`
}

func (x *BehaviorInventory) observe(status string) {
	x.Registered++
	switch status {
	case "complete":
		x.Complete++
	case "withdrawn":
		x.Withdrawn++
	case "incomplete":
		x.Incomplete++
	default:
		x.Missing++
	}
}

type BehaviorSupport struct {
	Label       string `json:"label"`
	Training    int    `json:"complete_training"`
	Calibration int    `json:"complete_calibration"`
	Ready       bool   `json:"meets_minimum"`
}

type BehaviorFit struct {
	Training         BehaviorInventory `json:"training"`
	Calibration      BehaviorInventory `json:"calibration"`
	Test             BehaviorInventory `json:"test"`
	Support          []BehaviorSupport `json:"support"`
	Ready            bool              `json:"all_labels_ready"`
	Majority         string            `json:"training_majority"`
	ThresholdPercent int               `json:"threshold_percent"`
}

type BehaviorDecision struct {
	Ref        string   `json:"ref"`
	Reason     string   `json:"reason"`
	Candidates []string `json:"candidates"`
	Prediction string   `json:"prediction"`
}

type BehaviorPredictions struct {
	Format            string             `json:"format"`
	Register          BehaviorRegister   `json:"registration"`
	DataSHA256        string             `json:"data_sha256"`
	DevelopmentSHA256 string             `json:"development_sha256"`
	Fit               BehaviorFit        `json:"fit"`
	Decisions         []BehaviorDecision `json:"decisions"`
	PredictionsSHA256 string             `json:"predictions_sha256,omitempty"`
}

// Only aggregate task quantities enter the fixed distance function. Both
// magnitude features use log2 bins. All coordinates are integer thousandths.
type behaviorPoint [4]int

func behaviorFeatures(r behaviorSummary) behaviorPoint {
	x := behaviorPoint{bits.Len(uint(r.Actions)) * 1000 / 8, bits.Len(uint(r.Elapsed)) * 1000 / 22}
	if r.Distinct != nil {
		x[2] = *r.Distinct * 1000 / r.Actions
		x[3] = *r.Retries * 1000 / r.Actions
	}
	return x
}

func behaviorDistance(x, y behaviorPoint) int {
	d := 0
	for i, v := range x {
		d += max(v, y[i]) - min(v, y[i])
	}
	return d
}

type behaviorClass struct {
	training    []behaviorPoint
	calibration []behaviorPoint
	center      behaviorPoint
	distances   []int
}

func (m *behaviorClass) fit() {
	// Deterministic lower coordinate median for even class sizes.
	coords := make([]int, len(m.training))
	for j := range m.center {
		for i, p := range m.training {
			coords[i] = p[j]
		}
		slices.Sort(coords)
		m.center[j] = coords[(len(coords)-1)/2]
	}
	m.distances = make([]int, len(m.calibration))
	for i, p := range m.calibration {
		m.distances[i] = behaviorDistance(p, m.center)
	}
	slices.Sort(m.distances)
}

const behaviorThresholdPercent = 10

// Split conformal inclusion using only the proposed class's held-out
// calibration scores. Count ties conservatively. The cutoff is strict.
func (m *behaviorClass) includes(x behaviorPoint) bool {
	d := behaviorDistance(x, m.center)
	n := len(m.distances)
	atLeast := n - sort.SearchInts(m.distances, d)
	return 100*(atLeast+1) > behaviorThresholdPercent*(n+1)
}

func (b *BehaviorExperiment) predict(raw, dev []byte) (*BehaviorPredictions, map[string]behaviorSummary, error) {
	rows, err := b.measurements(raw)
	if err != nil {
		return nil, nil, err
	}
	labels, err := b.judgments(dev, "development", rows)
	if err != nil {
		return nil, nil, err
	}
	p := &BehaviorPredictions{Format: "sahara-behavior-predictions-v1", Register: b.register,
		DataSHA256: behaviorDigest(raw), DevelopmentSHA256: behaviorDigest(dev),
		Fit: BehaviorFit{Ready: true, ThresholdPercent: behaviorThresholdPercent}}
	models := make(map[string]*behaviorClass)
	for _, l := range b.labels {
		models[l] = &behaviorClass{}
	}
	for _, ref := range b.refs {
		r := rows[ref]
		switch b.rows[ref].Split {
		case "test":
			p.Fit.Test.observe(r.Status)
		case "train":
			p.Fit.Training.observe(r.Status)
			if r.Status == "complete" {
				m := models[labels[ref]]
				m.training = append(m.training, behaviorFeatures(r))
			}
		case "calibration":
			p.Fit.Calibration.observe(r.Status)
			if r.Status == "complete" {
				m := models[labels[ref]]
				m.calibration = append(m.calibration, behaviorFeatures(r))
			}
		}
	}
	largest := 0
	for _, l := range b.labels {
		m := models[l]
		s := BehaviorSupport{Label: l, Training: len(m.training), Calibration: len(m.calibration)}
		s.Ready = s.Training >= behaviorMinTrain && s.Calibration >= behaviorMinCalibration
		p.Fit.Support = append(p.Fit.Support, s)
		p.Fit.Ready = p.Fit.Ready && s.Ready
		if s.Training > largest {
			p.Fit.Majority = l
			largest = s.Training
		}
	}
	if p.Fit.Ready {
		for _, m := range models {
			m.fit()
		}
	}
	for _, ref := range b.refs {
		if b.rows[ref].Split != "test" {
			continue
		}
		r := rows[ref]
		decision := BehaviorDecision{Ref: ref, Candidates: []string{}}
		switch {
		case r.Status == "":
			decision.Reason = "missing"
		case r.Status != "complete":
			decision.Reason = r.Status
		case !p.Fit.Ready:
			decision.Reason = "abstain_calibration"
		default:
			point := behaviorFeatures(r)
			for _, l := range b.labels {
				if models[l].includes(point) {
					decision.Candidates = append(decision.Candidates, l)
				}
			}
			switch len(decision.Candidates) {
			case 0:
				decision.Reason = "abstain_empty"
			case 1:
				decision.Reason = "singleton"
				decision.Prediction = decision.Candidates[0]
			default:
				decision.Reason = "abstain_ambiguous"
			}
		}
		p.Decisions = append(p.Decisions, decision)
	}
	// Bind every registered decision, including exclusions. Hash the compact
	// encoding before the (omitempty) digest is present. Both input file
	// digests refer to the original bytes, including whitespace.
	encoded, err := json.Marshal(p)
	if err != nil {
		return nil, nil, ErrBehaviorData
	}
	p.PredictionsSHA256 = behaviorDigest(encoded)
	return p, rows, nil
}

// Predict has no test label input. Verify the externally retained registration
// digest before reading the corresponding data and development judgments.
func (b *BehaviorExperiment) Predict(data, development []byte) (*BehaviorPredictions, error) {
	p, _, err := b.predict(data, development)
	return p, err
}
