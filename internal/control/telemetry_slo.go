package control

// ingressSLI describes the server's observed eligible request attempts. Each
// request is counted separately, including a legitimate idempotent retry.
// These observations neither measure listener availability nor establish that
// a remote client received the response.
type ingressSLI struct {
	EligibleAttempts int64               `json:"eligible_attempts_observed"`
	Successful       int64               `json:"successful_attempts_observed"`
	Failed           int64               `json:"failed_attempts_observed"`
	ExcludedRefusals int64               `json:"excluded_policy_or_validation_refusals_observed"`
	InvalidReceipts  int                 `json:"invalid_receipts_observed"`
	Coverage         string              `json:"coverage"`
	SuccessRatio     *float64            `json:"observed_success_ratio"`
	ObjectiveBPS     int                 `json:"objective_basis_points"`
	ObjectiveState   string              `json:"objective_state"`
	ErrorBudget      *ingressErrorBudget `json:"error_budget"`
}

type ingressErrorBudget struct {
	AllowedFailures   int64 `json:"allowed_failed_attempts"`
	ConsumedFailures  int64 `json:"consumed_failed_attempts"`
	RemainingFailures int64 `json:"remaining_failed_attempts"`
	Met               bool  `json:"objective_met"`
}

type ingressServiceLevels struct {
	Admission         ingressSLI `json:"event_admission"`
	HandlerCompletion ingressSLI `json:"handler_completion_after_admission"`
}

func newIngressSLI(totals ingressTotals, successful int, objectiveBPS int) ingressSLI {
	// Capacity and replica refusals are service failures. Other refusals in
	// the existing receipt contract represent validation, policy or conflict
	// outcomes; they do not consume a service's success budget. Requests
	// stopped before entering the interaction handler are not measured here.
	excluded := int64(totals.Refused - totals.Capacity - totals.Replica)
	eligible := int64(totals.Received) - excluded
	good := int64(successful)
	sli := ingressSLI{
		EligibleAttempts: eligible,
		Successful:       good,
		Failed:           eligible - good,
		ExcludedRefusals: excluded,
		InvalidReceipts:  totals.Invalid,
		Coverage:         totals.State,
		ObjectiveBPS:     objectiveBPS,
	}
	if eligible > 0 {
		ratio := float64(good) / float64(eligible)
		sli.SuccessRatio = &ratio
	}
	switch {
	case objectiveBPS == 0:
		sli.ObjectiveState = "unconfigured"
	case totals.State != "complete" || totals.Invalid > 0:
		sli.ObjectiveState = "insufficient_coverage"
	case eligible == 0:
		sli.ObjectiveState = "no_eligible_attempts"
	default:
		// The objective is a minimum success fraction. Round the maximum
		// tolerated failure count down, preserving the exact bound even
		// for very small windows or a 100% target. Avoid integer overflow
		// from multiplication before division.
		failureBPS := int64(10000 - objectiveBPS)
		allowed := eligible/10000*failureBPS + eligible%10000*failureBPS/10000
		sli.ObjectiveState = "evaluated"
		sli.ErrorBudget = &ingressErrorBudget{
			AllowedFailures:   allowed,
			ConsumedFailures:  sli.Failed,
			RemainingFailures: allowed - sli.Failed,
			Met:               sli.Failed <= allowed,
		}
	}
	return sli
}

func ingressSLIs(totals ingressTotals, admissionBPS, handlerBPS int) ingressServiceLevels {
	return ingressServiceLevels{
		Admission:         newIngressSLI(totals, totals.Accepted+totals.Duplicates, admissionBPS),
		HandlerCompletion: newIngressSLI(totals, totals.Ack, handlerBPS),
	}
}
