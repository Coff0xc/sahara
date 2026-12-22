package engine

import (
	"strconv"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/store"
)

func jobWindow(s store.Session, p model.Policy) string {
	scope := s.ID + ":" + strconv.Itoa(p.Version)
	if p.ExpiresAt != nil {
		scope += ":" + strconv.FormatFloat(*p.ExpiresAt, 'f', -1, 64)
	}
	return job.Window(s.SessionKey, scope)
}

func jobReply(obs model.Observation, s store.Session, p model.Policy, service string) (model.Reply, []string, string) {
	if !restoreAllowed(p, obs.SessionKey) {
		return restoreUnavailable(), nil, ""
	}
	window := jobWindow(s, p)
	if contains(s.Signals, job.Offered) && !job.HasWindow(s.Targets, window) {
		return model.Reply{Status: 409, Body: `{"error":"window_expired"}`, MediaType: "application/json", Source: "rules"}, nil, ""
	}
	result := job.Decide(s.SessionKey, window, obs.Transport, service, string(obs.Target), obs.JobProof, s.Signals)
	if obs.Target != job.Open {
		window = ""
	}
	return model.Reply{Status: result.Status, Body: result.Body, MediaType: "application/json", Source: "rules"}, result.Signals, window
}
