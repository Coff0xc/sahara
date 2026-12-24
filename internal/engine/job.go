package engine

import (
	"strconv"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/store"
)

func jobWindow(s store.Session, p model.Policy, deployment store.WorkflowDeployment) string {
	scope := s.ID + ":" + strconv.Itoa(p.Version)
	if p.ExpiresAt != nil {
		scope += ":" + strconv.FormatFloat(*p.ExpiresAt, 'f', -1, 64)
	}
	return job.Window(s.SessionKey, scope+deployment.Scope())
}

func jobReply(obs model.Observation, s store.Session, p model.Policy, service string, deployment store.WorkflowDeployment) (model.Reply, []string, string) {
	if obs.JobPolicyVersion > 0 && obs.JobPolicyVersion != p.Version {
		return model.Reply{Status: 409, Body: `{"error":"policy_changed"}`, MediaType: "application/json", Source: "rules"}, nil, ""
	}
	if !jobAllowed(p, obs.SessionKey, contains(s.Signals, job.SSHJoined)) {
		reply := restoreUnavailable()
		if p.Mode == "adaptive" && p.ChallengeEnabled {
			reply.Body = `{"error":"not_sampled"}`
		}
		return reply, nil, ""
	}
	window := jobWindow(s, p, deployment)
	if contains(s.Signals, job.Offered) && !job.HasWindow(s.Targets, window) {
		if deployment.Generation > 0 {
			return workflowError("scenario_changed"), nil, ""
		}
		return workflowError("window_expired"), nil, ""
	}
	result := deployment.Definition.Decide(s.SessionKey, window, obs.Transport, service, string(obs.Target), obs.JobProof, s.Signals)
	if obs.Target != job.Open {
		window = ""
	}
	return model.Reply{Status: result.Status, Body: result.Body, MediaType: "application/json", Source: "rules"}, result.Signals, window
}

// A redeemed handoff inherits the issuer's sample for this policy window.
func jobAllowed(p model.Policy, key string, linked bool) bool {
	return p.Mode == "adaptive" && p.ChallengeEnabled && p.SamplePercent > 0 &&
		(linked || restoreAllowed(p, key))
}

func workflowError(code string) model.Reply {
	return model.Reply{Status: 409, Body: `{"error":"` + code + `"}`, MediaType: "application/json", Source: "rules"}
}
