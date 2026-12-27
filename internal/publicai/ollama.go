package publicai

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/scenario"
)

type ollamaCounters struct {
	catalog, inference, errors      atomic.Uint64
	started, completed, interrupted atomic.Uint64
}

func (s *Server) ollamaStatus(w http.ResponseWriter) {
	m := &s.ollama
	writeJSON(w, http.StatusOK, map[string]any{
		"policy_paused": s.Runtime.Paused(), "control_fresh": s.Runtime.ControlFresh(),
		"catalog_requests": m.catalog.Load(), "inference_requests": m.inference.Load(), "errors": m.errors.Load(),
		"streams_started": m.started.Load(), "streams_completed": m.completed.Load(), "streams_interrupted": m.interrupted.Load(),
	})
}

func (s *Server) ollamaAllowed(w http.ResponseWriter, peer string) bool {
	if s.Runtime.Blocked(peer) {
		writeError(w, http.StatusForbidden, "permission_error", "Request blocked.")
		return false
	}
	if s.Runtime.Paused() {
		writeError(w, http.StatusServiceUnavailable, "policy_paused", "Policy unavailable.")
		return false
	}
	return true
}

type ollamaWriter struct {
	http.ResponseWriter
	metrics *ollamaCounters
}

func (w *ollamaWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func directLocal(r *http.Request, peer string) bool {
	if !net.ParseIP(peer).IsLoopback() || r.URL.RawQuery != "" || r.URL.ForceQuery || r.URL.User != nil {
		return false
	}
	host := (&url.URL{Host: r.Host}).Hostname()
	if !strings.EqualFold(host, "localhost") && !net.ParseIP(host).IsLoopback() {
		return false
	}
	if addr, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr); ok && !addr.IP.IsLoopback() {
		return false
	}
	for name := range r.Header {
		key := strings.ToLower(name)
		if key == "via" || key == "forwarded" || key == "x-real-ip" || key == "origin" || strings.HasPrefix(key, "x-forwarded-") {
			return false
		}
	}
	return true
}

func ollamaEndpoint(path string) (enabled, catalog bool, method string) {
	switch path {
	case "/api/version", "/api/tags", "/api/ps":
		return true, true, http.MethodGet
	case "/api/show":
		return true, true, http.MethodPost
	case "/api/chat", "/api/generate", "/api/embed":
		return true, false, http.MethodPost
	}
	return false, false, ""
}

func (s *Server) ollamaModel(name string) bool {
	return name == s.Config.Model || !strings.Contains(s.Config.Model, ":") && name == s.Config.Model+":latest"
}

func (s *Server) serveOllamaCatalog(w http.ResponseWriter, kind string, match scenario.Match, r *http.Request, peer, path string, body map[string]any) {
	details := map[string]any{
		"format": "synthetic", "family": "sahara", "families": []string{"sahara"},
		"parameter_size": "0", "quantization_level": "none", "parent_model": "",
	}
	const modified = "2024-01-01T00:00:00Z"
	var result any
	outcome := "models_listed"
	switch path {
	case "/api/version":
		outcome = "version_requested"
		result = map[string]string{"version": "0.0.0-synthetic"}
	case "/api/ps":
		outcome = "running_models_listed"
		result = map[string]any{"models": []any{}}
	case "/api/tags":
		hash := sha256.Sum256([]byte("synthetic-catalog-v1:" + s.Config.Model))
		result = map[string]any{"models": []any{map[string]any{
			"name": s.Config.Model, "model": s.Config.Model, "digest": hex.EncodeToString(hash[:]), "details": details,
			"size": 0, "modified_at": modified,
		}}}
	case "/api/show":
		_, hasModel := body["model"]
		_, hasName := body["name"]
		name, ok := body["model"].(string)
		if hasName {
			name, ok = body["name"].(string)
		}
		_, verboseBool := body["verbose"].(bool)
		_, verbose := body["verbose"]
		if hasModel == hasName || !ok || strings.TrimSpace(name) == "" || verbose && !verboseBool || len(body) > 1 && (!verbose || len(body) != 2) {
			s.record(r.Context(), peer, path, kind, match, "invalid_input", 0, "")
			writeError(w, 400, "invalid_request_error", "Invalid model details request.")
			return
		}
		if !s.ollamaModel(name) {
			s.record(r.Context(), peer, path, kind, match, "model_not_found", 0, "")
			writeError(w, 404, "not_found_error", "Unknown model.")
			return
		}
		outcome = "model_retrieved"
		result = map[string]any{"details": details, "modified_at": modified, "capabilities": []string{"completion", "embedding"},
			"model_info": map[string]any{"general.architecture": "sahara", "general.parameter_count": 0},
			"template":   "", "parameters": "", "modelfile": ""}
	default:
		writeError(w, 404, "not_found_error", "Unknown request URL.")
		return
	}
	if err := s.record(r.Context(), peer, path, kind, match, outcome, 0, ""); err != nil {
		recordingUnavailable(w, err)
		return
	}
	if r.Context().Err() != nil {
		return
	}
	if auth, active := s.authenticate(r); auth != "planted" || active.ID != match.ID {
		writeError(w, 401, "invalid_api_key", "Invalid API key.")
		return
	}
	if s.ollamaAllowed(w, peer) {
		writeJSON(w, 200, result)
	}
}

// Convert the supported text subset to the existing accounting pipeline.
// Keep generation controls, local model management, multimodal data and
// nonempty tool descriptions outside this synthetic protocol surface.
func normalizeOllamaInput(body map[string]any, path string) bool {
	model, ok := body["model"].(string)
	if !ok || model == "" || model != strings.TrimSpace(model) {
		return false
	}
	chat := path == "/api/chat"
	for k, v := range body {
		switch k {
		case "model", "stream":
		case "messages":
			if !chat {
				return false
			}
		case "prompt", "system":
			if chat {
				return false
			}
			if _, ok := v.(string); !ok {
				return false
			}
		case "tools":
			tools, ok := v.([]any)
			if !chat || !ok || len(tools) != 0 {
				return false
			}
		case "options":
			options, ok := v.(map[string]any)
			if !ok || len(options) > 0 {
				return false
			}
		case "raw", "think", "logprobs":
			if v != false {
				return false
			}
		case "format":
			if v != "" {
				return false
			}
		default:
			return false
		}
	}
	if !chat {
		prompt, _ := body["prompt"].(string)
		if strings.TrimSpace(prompt) == "" {
			return false
		}
		messages := []any{}
		if system, _ := body["system"].(string); system != "" {
			messages = append(messages, map[string]any{"role": "system", "content": system})
		}
		body["messages"] = append(messages, map[string]any{"role": "user", "content": prompt})
		return true
	}
	messages, ok := body["messages"].([]any)
	if !ok || len(messages) == 0 || len(messages) > maxMessages {
		return false
	}
	for _, raw := range messages {
		message, ok := raw.(map[string]any)
		if !ok || len(message) != 2 {
			return false
		}
		switch message["role"] {
		case "system", "user", "assistant":
		default:
			return false
		}
		text, ok := message["content"].(string)
		if !ok || strings.TrimSpace(text) == "" {
			return false
		}
	}
	return true
}

func (s *Server) serveOllamaText(r *http.Request, w http.ResponseWriter, match scenario.Match, answer string, prompt, completion int, stream bool) {
	ctx, path := r.Context(), r.URL.Path
	chunk := func(text string, done bool) map[string]any {
		out := map[string]any{"model": s.Config.Model, "created_at": s.now().UTC().Format(time.RFC3339Nano), "done": done}
		if path == "/api/chat" {
			out["message"] = map[string]string{"role": "assistant", "content": text}
		} else {
			out["response"] = text
		}
		if done {
			out["done_reason"] = "stop"
			out["prompt_eval_count"] = prompt
			out["eval_count"] = completion
			out["total_duration"] = 0
			out["load_duration"] = 0
			out["prompt_eval_duration"] = 0
			out["eval_duration"] = 0
		}
		return out
	}
	if !stream {
		writeJSON(w, http.StatusOK, chunk(answer, true))
		return
	}
	if ctx.Err() != nil {
		return
	}
	s.ollama.started.Add(1)
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	peer := api.Peer(r)
	write := func(text string, done bool) bool {
		if ctx.Err() != nil || s.Runtime.Paused() || s.Runtime.Blocked(peer) {
			return false
		}
		if auth, active := s.authenticate(r); auth != "planted" || active.ID != match.ID {
			return false
		}
		raw, err := json.Marshal(chunk(text, done))
		if err != nil {
			return false
		}
		frame := append(raw, '\n')
		if n, err := w.Write(frame); err != nil || n != len(frame) || ctx.Err() != nil {
			return false
		}
		err = http.NewResponseController(w).Flush()
		return (err == nil || errors.Is(err, http.ErrNotSupported)) && ctx.Err() == nil
	}
	for word := range strings.SplitAfterSeq(answer, " ") {
		if word != "" && !write(word, false) {
			s.ollama.interrupted.Add(1)
			return
		}
	}
	if !write("", true) {
		s.ollama.interrupted.Add(1)
		return
	}
	s.ollama.completed.Add(1)
}
