package control

// Explicitly grant management operations. An organization administrator is
// never an approver or an evidence reader, even on a center which still
// accepts the legacy credentials. New routes are denied until classified.
func administratorRoute(pattern string) bool {
	switch pattern {
	case activityAuthorizationRoute:
		return true
	case "POST /api/v1/ai-trials/plan":
		return true
	case "GET /api/v1/cases/{id}/sources", "POST /api/v1/cases/{id}/sources":
		return true
	case "GET /api/v1/external-observations/sources", "GET /api/v1/external-observations/{source}/records", "GET /api/v1/external-observations/{source}/records/{event}",
		"POST /api/v1/external-observations/reconcile", "GET /api/v1/external-observations/intelligence", "POST /api/v1/external-observations/intelligence",
		"POST /api/v1/external-observations/import", "POST /api/v1/external-observations/prune":
		return true
	case "GET /api/v1/defense-regressions", "POST /api/v1/defense-regressions",
		"GET /api/v1/defense-regressions/{id}/analysis", "POST /api/v1/defense-regressions/check",
		"GET /api/v1/defense-regressions/{id}", "POST /api/v1/defense-regressions/{id}",
		"GET /api/v1/defense-regressions/{id}/case":
		return true
	case "GET /api/v1/telemetry", "POST /api/v1/telemetry/aggregate":
		return true
	case "GET /api/v1/ai-trials/{trial_id}/labels", "GET /api/v1/ai-trials/catalog", "GET /api/v1/ai-trials", "POST /api/v1/ai-trials", "GET /api/v1/ai-trials/{trial_id}",
		"GET /api/v1/ai-trials/{trial_id}/report", "POST /api/v1/ai-trials/{trial_id}/verify", "POST /api/v1/ai-trials/{trial_id}/seal", "POST /api/v1/ai-trials/fact-review", "POST /api/v1/ai-trials/fact-benchmark", "POST /api/v1/ai-trials/score", "GET /api/v1/model-audit":
		return true
	case "GET /api/v1/operator/session", "GET /api/v1/operator/sessions", "POST /api/v1/operator/sessions/revoke",
		"GET /api/v1/operators", "GET /api/v1/operators/{id}/history", "GET /api/v1/operators/{id}/sessions",
		"POST /api/v1/operators/{id}/sessions/revoke", "POST /api/v1/operators/{id}/change",
		"GET /api/v1/overview", "POST /api/v1/training", "GET /api/v1/audit", "GET /api/v1/reports/operations",
		"GET /api/v1/health", "GET /metrics", "GET /api/v1/events/siem", "GET /api/v1/events/export",
		"GET /api/v1/alerts", "PATCH /api/v1/alerts/{alert_id}", "POST /api/v1/event-search",
		"GET /api/v1/sessions", "GET /api/v1/sessions/{session_id}", sessionPathRoute, "GET /api/v1/sessions/{session_id}/analysis",
		"GET /api/v1/activity-groups", "GET /api/v1/ssh-connections", "GET /api/v1/events/{event_id}/chain",
		"GET /api/v1/workflow-timeline", workflowReplayRoute, "GET /api/v1/workflow-handoffs/{event_id}",
		"POST /api/v1/workflow-handoffs/{event_id}/revoke":
		return true
	case "GET /api/v1/case-queue", "GET /api/v1/cases/{id}/assignments", "POST /api/v1/cases/{id}/assignments",
		"GET /api/v1/cases", "POST /api/v1/cases", "GET /api/v1/cases/{id}", "GET /api/v1/cases/{id}/coverage", "POST /api/v1/cases/{id}/reviews",
		"POST /api/v1/cases/{id}/export", "POST /api/v1/case-shadow", "POST /api/v1/case-advisories",
		"GET /api/v1/cases/{id}/advisories", "POST /api/v1/cases/{id}/advisories",
		"GET /api/v1/cases/{id}/advisories/{sample}/history", "POST /api/v1/cases/{id}/advisories/{sample}/reviews":
		return true
	case "POST /api/v1/automation/advisory", "POST /api/v1/automation/compare", "POST /api/v1/automation/feedback", "POST /api/v1/automation/learning", "POST /api/v1/automation/library", "GET /api/v1/automation", "PUT /api/v1/automation", "POST /api/v1/sessions/{session_id}/review":
		return true
	case "GET /api/v1/enterprise/events/{event_id}", "POST /api/v1/enterprise/plan/preview", "GET /api/v1/enterprise/inventory", "POST /api/v1/enterprise/inventory/preview", "PUT /api/v1/enterprise/inventory":
		return true
	case sceneReadRoute, sceneWriteRoute, sceneGenerateRoute,
		swarmAdviceRoute, "GET /api/v1/swarm", "PUT /api/v1/swarm", "GET /api/v1/site-topology", "GET /api/v1/nodes", "POST /api/v1/nodes", "POST /api/v1/nodes/{node_id}/credentials",
		nodeLabelReadRoute, nodeLabelWriteRoute,
		"POST /api/v1/nodes/{node_id}/evidence-key", "DELETE /api/v1/nodes/{node_id}/credentials",
		"GET /api/v1/nodes/{node_id}/policy", "PUT /api/v1/nodes/{node_id}/policy", "DELETE /api/v1/nodes/{node_id}/policy",
		"POST /api/v1/fleet/prepare", "POST /api/v1/fleet/activate", "POST /api/v1/fleet/status",
		"POST /api/v1/fleet/witness", "POST /api/v1/fleet/recover",
		"GET /api/v1/policy", "PUT /api/v1/policy",
		"GET /api/v1/source-rules", "DELETE /api/v1/source-rules/{source_ref}",
		"GET /api/v1/sessions/{session_id}/source-rules", "PUT /api/v1/sessions/{session_id}/source-rules/{source_ref}",
		"POST /api/v1/sessions/{session_id}/containment", "DELETE /api/v1/sessions/{session_id}/containment",
		"GET /api/v1/gateway/rules", "POST /api/v1/gateway/rules", "DELETE /api/v1/gateway/rules/{id}",
		"GET /api/v1/gateway/decisions", "GET /api/v1/agent-events", "GET /api/v1/agent-baselines",
		"PUT /api/v1/agent-baselines/{agent_id}", "PUT /api/v1/agent-baselines/refs/{agent_ref}", "GET /api/v1/ai-decoy":
		return true
	case "GET /api/v1/decoys", "POST /api/v1/decoys", "POST /api/v1/decoys/{id}/{action}", "DELETE /api/v1/decoys/{id}",
		"GET /api/v1/decoys/{id}/hits", "PUT /api/v1/decoys/{id}/publication", "PUT /api/v1/decoy-hits/{id}",
		simulationRoute, "GET /api/v1/scenario-deployments", "GET /api/v1/scenario-templates", "POST /api/v1/scenario-workflow-releases", "GET /api/v1/scenario-workflow-releases",
		"POST /api/v1/scenario-workflow-preview", "PUT /api/v1/scenarios/{scenario_id}/nodes/{node_id}/deployment",
		"POST /api/v1/scenarios/{scenario_id}/nodes/{node_id}/revoke", "POST /api/v1/scenarios/{scenario_id}/nodes/{node_id}/cleanup",
		"GET /api/v1/connectors", "PUT /api/v1/connectors/{id}", "POST /api/v1/connectors/preview",
		"POST /api/v1/connectors/{id}/revoke", "GET /api/v1/deliveries", "POST /api/v1/deliveries/{id}/{action}",
		"GET /api/v1/deliveries/{id}/handoff-status", "POST /api/v1/deliveries/{id}/handoff-status":
		return true
	}
	return false
}
