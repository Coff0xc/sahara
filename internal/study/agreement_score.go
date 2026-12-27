package study

import (
	"io"
	"slices"
)

// Reviewer positions are local slots 1, 2 and 3. No roster IDs or free text
// are emitted by the scorer. Unknown and missing votes stay outside severity.
type AgreementCoverage struct {
	Drawn              int    `json:"drawn"`
	Known              [3]int `json:"known"`
	Unknown            [3]int `json:"unknown"`
	Missing            [3]int `json:"missing"`
	NotBlind           [3]int `json:"independent_blind_not_confirmed"`
	Paired             [3]int `json:"paired_12_13_23"`
	Complete           int    `json:"three_known"`
	Unanimous          int    `json:"unanimous"`
	Split              int    `json:"two_to_one"`
	IncompleteMajority int    `json:"two_agree_third_unavailable"`
	Majority           int    `json:"majority"`
	Divided            int    `json:"three_distinct"`
	Unresolved         int    `json:"insufficient_votes"`
	NoMajority         int    `json:"no_majority"`
	Disagreement       int    `json:"any_known_disagreement"`
	Predicted          int    `json:"classified_predictions"`
	Scored             int    `json:"prediction_and_majority"`
}
type AgreementStratumReport struct {
	Band            string             `json:"band"`
	Population      *int               `json:"population"`
	Weight          *float64           `json:"design_weight"`
	Counts          AgreementCoverage  `json:"counts"`
	ReviewerCells   [3]AgreementMatrix `json:"sample_matrices_12_13_23"`
	PredictionCells AgreementMatrix    `json:"sample_matrix_majority_by_predictor"`
}
type AgreementClass struct {
	Severity  string   `json:"severity"`
	Reference float64  `json:"reference_support"`
	Assigned  float64  `json:"column_support"`
	Precision *float64 `json:"precision"`
	Recall    *float64 `json:"recall"`
	F1        *float64 `json:"f1"`
}
type AgreementMatrix [4][4]float64
type AgreementMetrics struct {
	Pairs     int               `json:"observed_pairs"`
	Mass      float64           `json:"matrix_total"`
	Matrix    AgreementMatrix   `json:"matrix"`
	Agreement *float64          `json:"observed_agreement"`
	Chance    *float64          `json:"expected_agreement"`
	Kappa     *float64          `json:"cohen_kappa"`
	Classes   [4]AgreementClass `json:"classes"`
	MacroF1   *float64          `json:"macro_f1_four_classes"`
}
type AgreementProjection struct {
	Population *int              `json:"population"`
	Drawn      int               `json:"drawn"`
	Blocked    []string          `json:"blocked_by"`
	Estimates  *AgreementMetrics `json:"estimates"`
}
type AgreementComparison struct {
	Rows       string               `json:"rows"`
	Columns    string               `json:"columns"`
	Sample     AgreementMetrics     `json:"sample_unweighted"`
	Whole      AgreementProjection  `json:"full_frame_design_weighted"`
	Classified *AgreementProjection `json:"classified_predictions_only_design_weighted,omitempty"`
}
type AgreementReport struct {
	Version         int                      `json:"version"`
	Source          string                   `json:"source"`
	Unit            string                   `json:"unit"`
	FrameSHA256     string                   `json:"frame_sha256"`
	Predictor       string                   `json:"predictor"`
	PredictorSHA256 string                   `json:"predictor_sha256"`
	RubricSHA256    string                   `json:"rubric_sha256"`
	Design          string                   `json:"design"`
	Classes         []string                 `json:"matrix_order"`
	Counts          AgreementCoverage        `json:"counts"`
	Strata          []AgreementStratumReport `json:"strata"`
	Humans          [3]AgreementComparison   `json:"reviewer_pairs"`
	Prediction      AgreementComparison      `json:"predictor_vs_majority"`
	Scope           string                   `json:"scope"`
}

func agreementRatio(num, den float64) *float64 {
	if den <= 0 {
		return nil
	}
	v := num / den
	return &v
}

// An ordinary nominal Cohen kappa computed on raw or design-expanded cells.
// Weighting corrects the sampling mix, not distances between severities.
func agreementMetrics(m AgreementMatrix, pairs int) AgreementMetrics {
	r := AgreementMetrics{Pairs: pairs, Matrix: m}
	var rows, cols [4]float64
	var matched, mismatched float64
	for i := range m {
		for j, n := range m[i] {
			r.Mass += n
			rows[i] += n
			cols[j] += n
			if i == j {
				matched += n
			} else {
				mismatched += n
			}
		}
	}
	var expectedSame, expectedOther, macro float64
	complete := true
	for i := range rows {
		expectedSame += rows[i] * cols[i]
		for j := range cols {
			if i != j {
				expectedOther += rows[i] * cols[j]
			}
		}
		c := AgreementClass{Severity: agreementBands[i], Reference: rows[i], Assigned: cols[i],
			Precision: agreementRatio(m[i][i], cols[i]), Recall: agreementRatio(m[i][i], rows[i]), F1: agreementRatio(2*m[i][i], rows[i]+cols[i])}
		r.Classes[i] = c
		if c.F1 == nil {
			complete = false
		} else {
			macro += *c.F1
		}
	}
	if complete {
		r.MacroF1 = agreementRatio(macro, 4)
	}
	r.Agreement = agreementRatio(matched, r.Mass)
	r.Chance = agreementRatio(expectedSame, r.Mass*r.Mass)
	// Compute the expected disagreement mass directly to avoid cancellation
	// with highly imbalanced strata. A one-class constant has undefined kappa.
	r.Kappa = agreementRatio(expectedOther-mismatched*r.Mass, expectedOther)
	return r
}

type agreementStatistics struct {
	counts   AgreementCoverage
	matrices [4]AgreementMatrix
}

var reviewPairs = [3][2]int{{0, 1}, {0, 2}, {1, 2}}

func (s *agreementStatistics) add(ref string, band int, ballots agreementBallots) {
	c := &s.counts
	c.Drawn++
	if band < 4 {
		c.Predicted++
	}
	classes := [3]int{-1, -1, -1}
	var freq [4]int
	valid, distinct, majority := 0, 0, -1
	for i, all := range ballots {
		vote, ok := all[ref]
		if !ok {
			c.Missing[i]++
			continue
		}
		if !vote.independent {
			c.NotBlind[i]++
		}
		if vote.class == 4 {
			c.Unknown[i]++
			continue
		}
		c.Known[i]++
		classes[i] = vote.class
		valid++
		freq[vote.class]++
		if freq[vote.class] == 1 {
			distinct++
		}
		if freq[vote.class] >= 2 {
			majority = vote.class
		}
	}
	for index, pair := range reviewPairs {
		a, b := classes[pair[0]], classes[pair[1]]
		if a >= 0 && b >= 0 {
			c.Paired[index]++
			s.matrices[index][a][b]++
		}
	}
	if distinct > 1 {
		c.Disagreement++
	}
	if valid == 3 {
		c.Complete++
	}
	if majority < 0 {
		c.NoMajority++
		if valid == 3 {
			c.Divided++
		} else {
			c.Unresolved++
		}
		return
	}
	c.Majority++
	switch {
	case valid < 3:
		c.IncompleteMajority++
	case distinct == 1:
		c.Unanimous++
	default:
		c.Split++
	}
	if band < 4 {
		c.Scored++
		s.matrices[3][majority][band]++
	}
}

func (r *AgreementProjection) block(reason string) {
	if !slices.Contains(r.Blocked, reason) {
		r.Blocked = append(r.Blocked, reason)
	}
}

func projectAgreement(strata []AgreementStratumReport, stats *[6]agreementStatistics, index int, design string) AgreementProjection {
	result := AgreementProjection{Blocked: []string{}}
	if design != "stratified_random" {
		result.block("no_probability_design")
	}
	var weighted AgreementMatrix
	size, pairs := 0, 0
	known := true
	for h, s := range strata {
		c := s.Counts
		result.Drawn += c.Drawn
		if s.Population == nil {
			known = false
			result.block("unknown_population")
		} else {
			size += *s.Population
			if *s.Population == 0 {
				continue
			}
			if c.Drawn == 0 {
				result.block("unsampled_stratum")
			}
		}
		if index == 3 {
			if h >= 4 {
				result.block("no_four_class_prediction")
				continue
			}
			if c.Complete != c.Drawn {
				result.block("incomplete_review")
			}
			if c.NoMajority != 0 {
				result.block("no_majority")
			}
			if c.NotBlind != [3]int{} {
				result.block("blindness_unconfirmed")
			}
			pairs += c.Scored
		} else {
			pair := reviewPairs[index]
			if c.Paired[index] != c.Drawn {
				result.block("incomplete_pair")
			}
			if c.NotBlind[pair[0]]+c.NotBlind[pair[1]] > 0 {
				result.block("blindness_unconfirmed")
			}
			pairs += c.Paired[index]
		}
		if s.Weight != nil {
			for row, values := range stats[h].matrices[index] {
				for col, n := range values {
					weighted[row][col] += n * (*s.Weight)
				}
			}
		}
	}
	if known {
		result.Population = &size
		if size == 0 {
			result.block("empty_population")
		}
	}
	if len(result.Blocked) == 0 {
		metrics := agreementMetrics(weighted, pairs)
		result.Estimates = &metrics
	}
	return result
}

// ScoreAgreement requires the externally frozen frame digest. An omitted vote
// is counted as missing. It cannot be synthesized by the other reviewers.
func (p *FrozenAgreement) ScoreAgreement(expected string, readers [3]io.Reader) (AgreementReport, error) {
	ballots, err := p.reviews(expected, readers)
	if err != nil {
		return AgreementReport{}, err
	}
	var total agreementStatistics
	var split [6]agreementStatistics
	for _, ref := range p.drawn {
		band := p.selected[ref]
		total.add(ref, band, ballots)
		split[band].add(ref, band, ballots)
	}
	f := p.frame
	report := AgreementReport{
		Version: 1, Source: f.Source, Unit: f.Unit, FrameSHA256: p.digest, Predictor: f.Predictor, PredictorSHA256: f.PredictorSHA256,
		RubricSHA256: f.RubricSHA256, Design: f.Design, Classes: slices.Clone(agreementBands[:4]), Counts: total.counts,
		Scope: "Agreement within the registered frame only. Reviewer independence, blinding, completeness of the roster and label validity require external checks. No detection or identity inference.",
	}
	for h, s := range f.Strata {
		row := AgreementStratumReport{Band: s.Band, Counts: split[h].counts,
			ReviewerCells: [3]AgreementMatrix(split[h].matrices[:3]), PredictionCells: split[h].matrices[3]}
		if s.Population != nil {
			n := *s.Population
			row.Population = &n
			if f.Design == "stratified_random" {
				row.Weight = agreementRatio(float64(n), float64(s.Draw))
			}
		}
		report.Strata = append(report.Strata, row)
	}
	names := [3]string{"reviewer_1", "reviewer_2", "reviewer_3"}
	for i, pair := range reviewPairs {
		report.Humans[i] = AgreementComparison{Rows: names[pair[0]], Columns: names[pair[1]], Sample: agreementMetrics(total.matrices[i], total.counts.Paired[i]), Whole: projectAgreement(report.Strata, &split, i, f.Design)}
	}
	sub := projectAgreement(report.Strata[:4], &split, 3, f.Design)
	report.Prediction = AgreementComparison{Rows: "human_majority", Columns: f.Predictor, Sample: agreementMetrics(total.matrices[3], total.counts.Scored),
		Whole: projectAgreement(report.Strata, &split, 3, f.Design), Classified: &sub}
	return report, nil
}
