package sensor

import (
	"maps"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/privacy"
	"github.com/Coff0xc/sahara/internal/swarm"
)

type swarmRuntime struct {
	mu      sync.Mutex
	applied swarm.Report
	routes  map[string]swarm.Service
	seen    time.Time
}

func (s *swarmRuntime) snapshot() *swarm.Report {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.applied.Generation == 0 {
		return nil
	}
	r := s.applied
	r.Counts = maps.Clone(r.Counts)
	return &r
}

func (s *swarmRuntime) apply(p *swarm.Program, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p == nil || p.Generation < 1 || p.Revision < 0 || p.Services == nil || !swarm.ValidLanguage(p.Language) || !swarm.Valid(p.Services) {
		s.routes = nil
		s.applied = swarm.Report{}
		return
	}
	s.seen = now
	same := p.Revision == s.applied.Revision && p.Generation == s.applied.Generation &&
		p.Language == s.applied.Language && len(p.Services) == len(s.applied.Counts)
	for _, id := range p.Services {
		if _, ok := s.applied.Counts[id]; !ok {
			same = false
			break
		}
	}
	if same {
		return
	}
	routes := make(map[string]swarm.Service, len(p.Services))
	counts := make(map[string]int64, len(p.Services))
	for _, id := range p.Services {
		entry, _ := swarm.Lookup(id)
		routes[entry.Path] = entry
		counts[id] = 0
	}
	s.routes = routes
	s.applied = swarm.Report{Language: p.Language, Revision: p.Revision, Generation: p.Generation, Counts: counts}
}

// Shared HTTP admission, source blocks and policy checks run before this
// handler. No extra listeners, commands, request bodies or credentials.
func (v *Runtime) serveSwarm(w http.ResponseWriter, r *http.Request, clean, peer string) bool {
	s := &v.swarm
	s.mu.Lock()
	item, ok := s.routes[clean]
	lang := s.applied.Language
	seen, rev, gen := s.seen, s.applied.Revision, s.applied.Generation
	s.mu.Unlock()
	if !ok {
		return false
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		api.Error(w, 405, "read_only")
		return true
	}
	now := v.now()
	if now.Before(seen) || now.Sub(seen) > policyStaleAfter || v.Paused() {
		api.Error(w, 503, "unavailable")
		return true
	}
	// Apply the same passive intent classification as the main HTTP listener.
	// Never include query strings, headers or bodies in the retained summary.
	agent := boundedHeader(r.UserAgent(), 256)
	session := privacy.HTTPGroup(v.Config.PrivacyKey, peer, agent, now)
	_, signals, _ := privacy.HTTPIntent(item.Path, boundedHeader(r.URL.RawQuery, 4096), "", agent, v.Persona)
	signals = markHTTP(r, "", signals, v.indicators.Load())
	obs := v.Observation(peer, session, "http", "status", signals, model.Method(r.Method), "")
	obs.Respond = false
	summary := r.Method + " " + item.Path + " · " + item.ID
	if err := v.Record(r.Context(), peer, obs, summary, summary, nil); err != nil || v.Paused() {
		api.Error(w, 503, "unavailable")
		return true
	}
	s.mu.Lock()
	if s.applied.Revision != rev || s.applied.Generation != gen {
		s.mu.Unlock()
		api.Error(w, 503, "unavailable")
		return true
	}
	s.applied.Counts[item.ID]++
	s.mu.Unlock()
	if lang == "" || lang == "auto" {
		lang = swarmLanguage(r.Header.Get("Accept-Language"))
		w.Header().Add("Vary", "Accept-Language")
	}
	body := swarm.Render(item, lang)
	w.Header().Set("Content-Language", lang)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write([]byte(body))
	}
	return true
}

func swarmLanguage(header string) string {
	best, lang := 0.0, "en"
	for _, v := range strings.Split(header, ",") {
		tag, params, weighted := strings.Cut(strings.TrimSpace(v), ";")
		base, _, _ := strings.Cut(strings.ToLower(tag), "-")
		if len(base) != 2 || !swarm.ValidLanguage(base) {
			continue
		}
		quality := 1.0
		if weighted {
			n, err := strconv.ParseFloat(strings.TrimPrefix(strings.TrimSpace(params), "q="), 64)
			if err != nil || n > 1 {
				continue
			}
			quality = n
		}
		if quality > best {
			best, lang = quality, base
		}
	}
	return lang
}
