package agentmark

import "slices"

// These labels are derived at the control plane, never accepted from a
// sensor. Each stage requires a separate, validated workflow observation.
const (
	Adapt   = "behavior_rule_change"
	Submit  = "behavior_plan_submit"
	Restore = "behavior_restore_plan"
)

func Behavior(s string) bool { return s == Adapt || s == Submit || s == Restore }

func Stages(signals []string) (string, []string) {
	switch {
	case slices.Contains(signals, "job_matched"):
		return Adapt, []string{"job_listed", "job_changed", "job_matched"}
	case slices.Contains(signals, "job_denied"):
		return Submit, []string{"job_listed", "job_matched", "job_denied"}
	case slices.Contains(signals, "restore_write_attempt"):
		return Restore, []string{"restore_offered", "restore_previewed", "restore_write_attempt"}
	}
	return "", nil
}
