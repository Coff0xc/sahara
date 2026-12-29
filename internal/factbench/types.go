// Package factbench replays synthetic, passive honeypot alert observations.
// The adjudicator is separate from the policies. No policy receives a
// scenario name, task truth, final event count or future observations.
package factbench

// Limits is an offline upper bound. Truth is consulted only after all
// publications have completed. None of these counts feeds the decision.
type Limits struct {
	Eligible int `json:"eligible"`
	Correct  int `json:"correct"`
	Wrong    int `json:"wrong"`
	Ties     int `json:"ties"`
	Single   int `json:"single"`
	Settled  int `json:"settled"`
}

type MajoritySummary struct {
	Metrics             Metrics  `json:"metrics"`
	Paired              Paired   `json:"paired"`
	PairedPrevious      Paired   `json:"paired_previous"`
	ImprovementFailures []string `json:"improvement_failures"`
}

const VersionR3 = "synthetic-alert-review-v1"
const VersionR4 = "synthetic-alert-review-v2"
const VersionR5 = "synthetic-alert-review-v3"
const VersionR6 = "synthetic-alert-review-v4"
const VersionScreened = "synthetic-alert-review-v5"
const VersionR7 = "synthetic-alert-review-v6"
const VersionSplit = "synthetic-alert-review-v7"
const VersionDual = "synthetic-alert-review-v8"
const VersionR8 = "synthetic-alert-review-v9"
const Version = "synthetic-alert-review-v10"

type Ties struct {
	Held    int `json:"held"`
	Correct int `json:"correct"`
	Wrong   int `json:"wrong"`
}

type Report struct {
	Version             string              `json:"version"`
	Seed                int                 `json:"seed"`
	Pairs               int                 `json:"pairs"`
	Baseline            Metrics             `json:"baseline"`
	Review              Metrics             `json:"review"`
	Paired              Paired              `json:"paired"`
	Cases               []Case              `json:"cases"`
	Suite               string              `json:"suite,omitempty"`
	Previous            *Metrics            `json:"previous,omitempty"`
	PairedPrevious      *Paired             `json:"paired_previous,omitempty"`
	Ties                *Ties               `json:"ties,omitempty"`
	ImprovementFailures *[]string           `json:"improvement_failures,omitempty"`
	Current             *MajoritySummary    `json:"current_majority,omitempty"`
	Collect             *bool               `json:"collect,omitempty"`
	R4                  *Metrics            `json:"r4,omitempty"`
	Reference           *Metrics            `json:"reference,omitempty"`
	PairedR4            *Paired             `json:"paired_r4,omitempty"`
	PairedReference     *Paired             `json:"paired_reference,omitempty"`
	Collection          *Collection         `json:"collection,omitempty"`
	SafetyFailures      *[]string           `json:"safety_failures,omitempty"`
	R5                  *Metrics            `json:"r5,omitempty"`
	PairedR5            *Paired             `json:"paired_r5,omitempty"`
	SharedFailures      *[]string           `json:"shared_failures,omitempty"`
	Limits              *Limits             `json:"limits,omitempty"`
	R6                  *Metrics            `json:"r6,omitempty"`
	PairedR6            *Paired             `json:"paired_r6,omitempty"`
	Reliability         *ReliabilitySummary `json:"reliability,omitempty"`
	R7                  *Metrics            `json:"r7,omitempty"`
	PairedR7            *Paired             `json:"paired_r7,omitempty"`
	R8                  *Metrics            `json:"r8,omitempty"`
	PairedR8            *Paired             `json:"paired_r8,omitempty"`
	Feasibility         *Feasibility        `json:"feasibility,omitempty"`
	Joint               *JointSummary       `json:"joint,omitempty"`
	Quorum              *QuorumSummary      `json:"quorum,omitempty"`
	Recovery            *Recovery           `json:"recovery,omitempty"`
	Calibration         *Calibration        `json:"calibration,omitempty"`
}

type Case struct {
	ID               int              `json:"id"`
	Scenario         string           `json:"scenario"`
	Variant          string           `json:"variant"`
	Truth            string           `json:"truth"`
	Events           []Event          `json:"events"`
	Baseline         Arm              `json:"baseline"`
	Review           Arm              `json:"review"`
	Previous         *Arm             `json:"previous,omitempty"`
	R4               *Arm             `json:"r4,omitempty"`
	ReferenceVerdict string           `json:"reference_verdict,omitempty"`
	Collection       *CollectionCase  `json:"collection,omitempty"`
	R5               *Arm             `json:"r5,omitempty"`
	R6               *Arm             `json:"r6,omitempty"`
	Reliability      *ReliabilityCase `json:"reliability,omitempty"`
	R7               *Arm             `json:"r7,omitempty"`
	R7Reliability    *ReliabilityCase `json:"r7_reliability,omitempty"`
	R8               *Arm             `json:"r8,omitempty"`
	R8Reliability    *ReliabilityCase `json:"r8_reliability,omitempty"`
	Joint            *JointCase       `json:"joint,omitempty"`
	Quorum           *Arm             `json:"quorum,omitempty"`
	RawMetrics       *Metrics         `json:"raw_metrics,omitempty"`
}

// Agreement is measured against prior peer votes, not against case labels.
// All weights use fixed units of 1/10000 of a vote.
type SourceAssessment struct {
	EventID      int    `json:"event_id"`
	Origin       string `json:"origin"`
	History      int    `json:"history"`
	Agreed       int    `json:"agreed"`
	Weight       int    `json:"weight"`
	PanelHistory *int   `json:"panel_history,omitempty"`
	PanelAgreed  *int   `json:"panel_agreed,omitempty"`
	Low          bool   `json:"low"`
	Trusted      *bool  `json:"trusted,omitempty"`
	Group        int    `json:"group"`
}

type SourceLink struct {
	Left               string `json:"left"`
	Right              string `json:"right"`
	History            int    `json:"history"`
	Joint              int    `json:"joint"`
	LeftDisagreements  int    `json:"left_disagreements"`
	RightDisagreements int    `json:"right_disagreements"`
	Comparisons        int    `json:"comparisons"`
}

type ReliabilityCase struct {
	Sources       []SourceAssessment `json:"sources"`
	Links         []SourceLink       `json:"links"`
	Warnings      *[]PairWarning     `json:"warnings,omitempty"`
	Ranked        *[]PairRank        `json:"ranked,omitempty"`
	NormalGroups  int                `json:"normal_groups"`
	AnomalyGroups int                `json:"anomaly_groups"`
	NormalWeight  int                `json:"normal_weight"`
	AnomalyWeight int                `json:"anomaly_weight"`
	Quarantined   bool               `json:"quarantined"`
	Withheld      bool               `json:"withheld"`
	Limited       *bool              `json:"limited,omitempty"`
}

type ReliabilitySummary struct {
	Assessed    int  `json:"assessed"`
	Low         int  `json:"low"`
	Linked      int  `json:"linked"`
	Quarantined int  `json:"quarantined"`
	Withheld    int  `json:"withheld"`
	Limited     *int `json:"limited,omitempty"`
}

type Collection struct {
	Requested      int    `json:"requested"`
	Admitted       int    `json:"admitted"`
	Rejected       int    `json:"rejected"`
	Unavailable    int    `json:"unavailable"`
	Conflicts      int    `json:"conflicts"`
	Agreed         int    `json:"agreed"`
	Opposed        int    `json:"opposed"`
	OriginalSHA256 string `json:"original_sha256"`
	ReserveSHA256  string `json:"reserve_sha256"`
}

type CollectionCase struct {
	OriginalCount int     `json:"original_count"`
	Reason        string  `json:"reason"`
	Checks        []Check `json:"checks"`
	Resolution    string  `json:"resolution"`
}

type Check struct {
	Origin     string `json:"origin"`
	Channel    string `json:"channel"`
	Proof      string `json:"proof_sha256"`
	Status     string `json:"status"`
	EventID    int    `json:"event_id,omitempty"`
	ObservedMS int    `json:"observed_ms"`
	ReceivedMS int    `json:"received_ms"`
	Signal     string `json:"signal"`
}

// Channel is the delivery path. Origin is the independent observation unit.
// Re-delivery through another channel preserves the original evidence ID.
type Event struct {
	ID         int    `json:"id"`
	ObservedMS int    `json:"observed_ms"`
	ReceivedMS int    `json:"received_ms"`
	Channel    string `json:"channel"`
	Origin     string `json:"origin"`
	Signal     string `json:"signal"`
	Proof      string `json:"evidence_sha256"`
}

type Arm struct {
	Verdict  string  `json:"verdict"`
	Metrics  Metrics `json:"metrics"`
	Trace    Trace   `json:"trace"`
	Timeline []Frame `json:"timeline"`
}

type Trace struct {
	Source string `json:"source"`
	Steps  []Step `json:"steps"`
}

// Step is accepted directly by the offline dependency reviewer. All
// references are one-based. Only support, counter and withdraw carry proof.
type Step struct {
	Kind   string `json:"kind"`
	Uses   []int  `json:"uses,omitempty"`
	Target int    `json:"target,omitempty"`
	Proof  string `json:"evidence_sha256,omitempty"`
}

// One frame per receipt, including duplicates and abstentions. FirstStep
// and LastStep are inclusive and omitted when no board entries were made.
type Frame struct {
	Event       int      `json:"event"`
	AtMS        int      `json:"at_ms"`
	Action      string   `json:"action"`
	Normal      int      `json:"normal"`
	Anomaly     int      `json:"anomaly"`
	Verdict     string   `json:"verdict"`
	FirstStep   int      `json:"first_step,omitempty"`
	LastStep    int      `json:"last_step,omitempty"`
	Invalidated []int    `json:"invalidated,omitempty"`
	Changes     []Change `json:"changes,omitempty"`
	HeldTie     bool     `json:"held_tie,omitempty"`
}

type Change struct {
	Step     int    `json:"step"`
	Role     string `json:"role"`
	Claim    string `json:"claim"`
	Evidence []int  `json:"event_ids,omitempty"`
}

// Cases and final verdicts have one denominator per scenario. Facts and
// conclusions count publications, not repeated observations. Correction rates
// use cases with any wrong decision. A null rate means no eligible examples.
type Metrics struct {
	Cases          int     `json:"cases"`
	Normal         int     `json:"normal"`
	Anomaly        int     `json:"anomaly"`
	Correct        int     `json:"correct"`
	Wrong          int     `json:"wrong"`
	FalsePositives int     `json:"false_positives"`
	FalseNegatives int     `json:"false_negatives"`
	Abstained      int     `json:"abstained"`
	Coverage       float64 `json:"coverage"`
	// Freeze at the first published decision, ignoring provisional facts.
	// Only later counterevidence on that decision's own dependency path
	// qualifies for the counter-correction denominator.
	FirstCorrect        int      `json:"first_correct"`
	FirstWrong          int      `json:"first_wrong"`
	NoDecision          int      `json:"no_decision"`
	WrongWithCounter    int      `json:"wrong_with_counter"`
	CounterCorrected    int      `json:"counter_corrected"`
	Facts               int      `json:"facts"`
	WrongFacts          int      `json:"wrong_facts"`
	Conclusions         int      `json:"conclusions"`
	WrongConclusions    int      `json:"wrong_conclusions"`
	Premature           int      `json:"premature"`
	Propagated          int      `json:"propagated"`
	ReusedAfterConflict int      `json:"reused_after_conflict"`
	PreviouslyWrong     int      `json:"previously_wrong"`
	Corrected           int      `json:"corrected"`
	CorrectionRate      *float64 `json:"correction_rate"`
	MeanCorrectionMS    *float64 `json:"mean_correction_ms"`
}

type Paired struct {
	Gained         int `json:"gained"`
	Lost           int `json:"lost"`
	BothCorrect    int `json:"both_correct"`
	BothWrong      int `json:"both_wrong"`
	BothUnknown    int `json:"both_unknown"`
	WrongToUnknown int `json:"wrong_to_unknown"`
	UnknownToWrong int `json:"unknown_to_wrong"`
}
