package bizsim

import "strconv"

// These are refinements of existing catalog entries. Keep the original
// creation schema and first path, including the original progress key.
func refineCloud(plans map[string]Recipe) {
	for _, group := range []struct {
		build func(Recipe) Recipe
		ids   []string
	}{
		{cloudDelegation, []string{"cloud-service-quotas", "k8s-resource-quotas", "kubeops-allocatable", "middleware-threads", "middleware-pools"}},
		{cloudStorage, []string{"docker-disk-usage", "docker-volumes", "kubeops-volume-usage", "objectstore-bucket"}},
		{cloudMemory, []string{"middleware-heap", "runtime-memory"}},
		{cloudSlots, []string{"cloud-vpc-networks", "vm-virtual-switches"}},
		{cloudStandby, []string{"cloudops-zone-spread", "vm-availability-groups", "middleware-instances", "k8s-pods"}},
		{cloudWindow, []string{"kubeops-disruption", "runtime-sandboxes"}},
		{cloudMeter, []string{"cloud-compute-instances", "cloudops-commitment", "cloudops-egress"}},
		{cloudCoverage, []string{"cloud-load-balancers"}},
		{cloudStability, []string{"docker-health-checks", "cloudops-health-check"}},
		{cloudReadiness, []string{"mesh-proxies", "k8s-services"}},
		{cloudOutcomes, []string{"mesh-outcomes"}},
		{cloudReconcile, []string{"docker-containers", "vm-guest-inventory", "middleware-transactions"}},
		{cloudRebuild, []string{"objectstore-integrity", "observability-spans"}},
		{cloudLatency, []string{"mesh-duration", "runtime-startup", "vm-disk-latency"}},
		{cloudDistribution, []string{"mesh-routes", "objectstore-distribution", "docker-container-stats"}},
		{cloudTrace, []string{"mesh-traces", "observability-traces", "observability-sampling"}},
		{cloudRequests, []string{"cloud-function-metrics", "objectstore-requests"}},
		{cloudCopies, []string{"objectstore-replication", "objectstore-versions", "vm-replication-jobs"}},
		{cloudCharges, []string{"cloud-billing-estimate", "cloudops-compute-cost", "cloudops-spend"}},
		{cloudRetain, []string{"objectstore-inventory", "observability-logs"}},
		{cloudReceipts, []string{"cloud-message-queues", "mesh-config-sync", "observability-routing", "runtime-pulls"}},
		{cloudAlerts, []string{"observability-alerts"}},
		{cloudScale, []string{"cloud-autoscaling-groups", "cloudops-burst", "k8s-horizontal-scaling", "kubeops-autoscale"}},
		{cloudReplace, []string{"k8s-deployments", "kubeops-rollout"}},
		{cloudSchedule, []string{"kubeops-placement", "middleware-timers", "objectstore-classes"}},
	} {
		for _, id := range group.ids {
			p := plans[id]
			p.Resource = id
			plans[id] = group.build(p)
		}
	}
}

type cloudRule struct {
	steps  []Step
	labels map[string]string
	allow  func(Record, Step) bool
	apply  func(Context, *Record, Command, *Record) string
}

// Keep old records on their original graph even on a fresh projection.
// New work uses the same admission checks, receipt handling and capacity
// accounting as the base recipe. No label or option is a user identifier.
func cloudExtend(p Recipe, rule cloudRule) Recipe {
	if p.Labels == nil {
		p.Labels = map[string]string{}
	}
	for k, v := range rule.labels {
		p.Labels[k] = v
	}
	oldCheck, oldGuard := p.Check, p.Guard
	p.Guard = func(ctx Context, r Record, s Step) bool {
		if oldGuard != nil && !oldGuard(ctx, r, s) {
			return false
		}
		if intakeState(r.State) {
			return true
		}
		if r.FlowVersion == 0 {
			for _, added := range rule.steps {
				if s.From == added.From && s.Action == added.Action {
					return false
				}
			}
			return true
		}
		return rule.allow == nil || rule.allow(r, s)
	}
	p.Check = func(ctx Context, old *Record, c Command, r *Record) string {
		if oldCheck != nil {
			if code := oldCheck(ctx, old, c, r); code != "" {
				return code
			}
		}
		if old == nil || old.FlowVersion == 0 {
			return ""
		}
		return rule.apply(ctx, old, c, r)
	}
	p.Steps = append(p.Steps, rule.steps...)
	return p
}

func cloudSet(r *Record, k string, n int) { r.Fields[k] = strconv.Itoa(n) }

func cloudAmount(state, action, to, label string, limit int) Step {
	return Step{From: state, Action: action, To: to, Label: label, Min: 1, Max: limit}
}

func cloudRemaining(r *Record) int { return r.Quantity - platformValue(r, "processed") }
