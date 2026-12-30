// Package publicai provides synthetic OpenAI-compatible requests and an
// optional, local-only Ollama text API.
// It never forwards a request to a real model provider. That is the product
// boundary, not a setting.
package publicai

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"math/rand"
	"mime"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Coff0xc/sahara/internal/aisynthetic"
	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/delivery"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/privacy"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/sensor"

	"github.com/google/uuid"
)

const (
	defaultModel     = "northstar-assistant-v1"
	modelDetailRoute = "/v1/models/{model}"
	maxBodyDefault   = 512 << 10
	maxMessages      = 256
	maxTokensDefault = 4096
)

// Config is fixed synthetic behaviour. There is deliberately no upstream URL.
type Config struct {
	Model             string
	ServiceName       string
	EnableOllama      bool
	MaxBodyBytes      int64
	Concurrency       int
	RequestsPerMinute int
	ModelListPerMin   int
	KeyDailyCalls     int
	KeyDailyTokens    int
	IPDailyCalls      int
	IPDailyTokens     int
	// LatencyMedian/LatencySigma/LatencyMax shape a log-normal response delay.
	// Zero median disables the delay. It leaves timing material for future
	// fingerprint research; it does not score anything today.
	LatencyMedian time.Duration
	LatencySigma  float64
	LatencyMax    time.Duration
	Now           func() time.Time
}

func DefaultConfig() Config {
	return Config{
		Model: defaultModel, MaxBodyBytes: maxBodyDefault, Concurrency: 32,
		RequestsPerMinute: 120, ModelListPerMin: 20,
		KeyDailyCalls: 2000, KeyDailyTokens: 2_000_000,
		IPDailyCalls: 5000, IPDailyTokens: 5_000_000, Now: time.Now,
		LatencyMedian: 0, LatencySigma: 0.6, LatencyMax: 20 * time.Second,
	}
}

type Server struct {
	Runtime *sensor.Runtime
	Config  Config
	now     func() time.Time

	delayMu              sync.Mutex
	rand                 *rand.Rand
	budget               *budgetStore
	budgetFailures       atomic.Uint64
	budgetRefusals       atomic.Uint64
	budgetRefundFailures atomic.Uint64
	ollama               ollamaCounters
	slots                chan struct{}

	acceptedLocal  atomic.Uint64
	acceptedCenter atomic.Uint64
	failedCapacity atomic.Uint64
	failedStorage  atomic.Uint64
}

func New(runtime *sensor.Runtime, cfg Config) (*Server, error) {
	if runtime == nil {
		return nil, errors.New("public AI adapter requires a sensor runtime")
	}
	if cfg.Model == "" {
		cfg.Model = defaultModel
	}
	if cfg.EnableOllama && !scenario.ValidModelID(cfg.Model) {
		return nil, errors.New("a valid scenario model ID is required for Ollama")
	}
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = maxBodyDefault
	}
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = 32
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.RequestsPerMinute <= 0 {
		cfg.RequestsPerMinute = 120
	}
	if cfg.ModelListPerMin <= 0 {
		cfg.ModelListPerMin = 120
	}
	if cfg.ModelListPerMin > maxWindowSamples || cfg.RequestsPerMinute > maxWindowSamples {
		return nil, errors.New("public AI per-minute limits cannot exceed 4096")
	}
	budget, err := openBudget(runtime.Config.StateDir, runtime.Config.SensorID, runtime.Config.PrivacyKey, cfg.Now)
	if err != nil {
		return nil, err
	}
	return &Server{
		Runtime: runtime, Config: cfg, now: cfg.Now,
		budget: budget,
		rand:   rand.New(rand.NewSource(time.Now().UnixNano())),
		slots:  make(chan struct{}, cfg.Concurrency),
	}, nil
}

// Close releases the quota database. The caller owns the sensor runtime.
func (value *Server) Close() error { return value.budget.db.Close() }

func (value *Server) Handler() http.Handler {
	return value.Runtime.HTTPHandler(http.HandlerFunc(value.serve))
}

func (value *Server) serve(writer http.ResponseWriter, request *http.Request) {
	peer := api.Peer(request)
	path := request.URL.Path
	if path == "/_publicai/healthz" && request.Method == http.MethodGet {
		// Liveness only: no synthetic content and no credential material.
		api.Text(writer, http.StatusOK, "ok"+string(rune(10)))
		return
	}
	if path == "/_publicai/recording" && request.Method == http.MethodGet && api.DirectLoopback(request) {
		writer.Header().Set("Cache-Control", "no-store")
		writeJSON(writer, http.StatusOK, map[string]uint64{"queued": value.acceptedLocal.Load(), "confirmed": value.acceptedCenter.Load(), "capacity_refused": value.failedCapacity.Load(), "recording_failed": value.failedStorage.Load()})
		return
	}
	if path == "/_publicai/budget" && request.Method == http.MethodGet && api.DirectLoopback(request) {
		value.budgetStatus(writer, request)
		return
	}
	ollama, catalog, method := ollamaEndpoint(path)
	if ollama || path == "/_publicai/ollama" {
		if !value.Config.EnableOllama || !directLocal(request) {
			writeError(writer, http.StatusNotFound, "not_found_error", "Unknown request URL.")
			return
		}
		if path == "/_publicai/ollama" && request.Method == http.MethodGet {
			value.ollamaStatus(writer)
			return
		}
		if !ollama {
			writer.Header().Set("Allow", http.MethodGet)
			writeError(writer, http.StatusMethodNotAllowed, "method_not_allowed", "Method not allowed.")
			return
		}
		writer = &ollamaWriter{ResponseWriter: writer, metrics: &value.ollama}
		if catalog {
			value.ollama.catalog.Add(1)
		} else {
			value.ollama.inference.Add(1)
		}
	}
	requestedModel, detail := strings.CutPrefix(path, "/v1/models/")
	if detail {
		// Keep the untrusted model name out of every evidence path, including
		// failed authentication, rate limiting and unknown model responses.
		if requestedModel == "" || len(requestedModel) > 96 {
			writeError(writer, http.StatusNotFound, "not_found_error", "Unknown request URL.")
			return
		}
		path = modelDetailRoute
	}
	modelRequest := path == "/v1/models" || detail || ollama && catalog
	embedding := path == "/v1/embeddings" || ollama && path == "/api/embed"
	if !ollama && !modelRequest && !embedding && path != "/v1/chat/completions" && path != "/v1/responses" {
		writeError(writer, http.StatusNotFound, "not_found_error", "Unknown request URL.")
		return
	}
	expected := http.MethodPost
	if ollama {
		expected = method
	} else if modelRequest {
		expected = http.MethodGet
	}
	if request.Method != expected {
		writer.Header().Set("Allow", expected)
		writeError(writer, http.StatusMethodNotAllowed, "method_not_allowed", "Method not allowed.")
		return
	}
	select {
	case value.slots <- struct{}{}:
		defer func() { <-value.slots }()
	default:
		writeError(writer, http.StatusTooManyRequests, "rate_limit_exceeded", "Concurrency limit reached.")
		return
	}
	authKind, match := value.authenticate(request)
	if value.Runtime.Blocked(peer) {
		writeError(writer, http.StatusForbidden, "permission_error", "Request blocked.")
		return
	}
	if authKind != "planted" {
		// Match a real provider: an unknown key is rejected at the auth point.
		// The attempt is still recorded as unknown_key, but no synthetic content
		// is handed out, so a probing client cannot enumerate or fingerprint us.
		value.record(request.Context(), peer, path, authKind, match, "unknown_key", 0, "")
		writeError(writer, http.StatusUnauthorized, "invalid_api_key", "Invalid API key.")
		return
	}
	if ollama && !value.ollamaAllowed(writer, peer) {
		return
	}
	category, limit, denied := "inference", value.Config.RequestsPerMinute, "rate_limited"
	if modelRequest {
		category, limit, denied = "models", value.Config.ModelListPerMin, "model_enumeration"
	}
	if err := value.budget.allow(request.Context(), category, peer, limit); err != nil {
		if !errors.Is(err, errQuota) {
			value.budgetUnavailable(writer)
			value.record(request.Context(), peer, path, authKind, match, "budget_unavailable", 0, "")
			return
		}
		value.budgetRefusals.Add(1)
		value.record(request.Context(), peer, path, authKind, match, denied, 0, "")
		writer.Header().Set("Retry-After", "60")
		writeError(writer, http.StatusTooManyRequests, "rate_limit_exceeded", "Rate limit reached.")
		return
	}
	if modelRequest && expected == http.MethodGet {
		if request.ContentLength != 0 || len(request.TransferEncoding) != 0 {
			value.record(request.Context(), peer, path, authKind, match, "invalid_body", 0, "")
			writeError(writer, http.StatusBadRequest, "invalid_request_error", "Request body is not supported.")
			return
		}
		if ollama {
			value.serveOllamaCatalog(writer, authKind, match, request, peer, path, nil)
		} else {
			value.serveModels(writer, authKind, match, request, peer, path, requestedModel)
		}
		return
	}
	if embedding {
		media, _, err := mime.ParseMediaType(request.Header.Get("Content-Type"))
		encoding := request.Header.Get("Content-Encoding")
		if err != nil || media != "application/json" || len(request.Header.Values("Content-Type")) != 1 ||
			len(request.Header.Values("Content-Encoding")) > 1 || encoding != "" && !strings.EqualFold(encoding, "identity") {
			value.record(request.Context(), peer, path, authKind, match, "invalid_body", 0, "")
			writeError(writer, http.StatusUnsupportedMediaType, "invalid_request_error", "JSON is required.")
			return
		}
	}
	raw, err := io.ReadAll(http.MaxBytesReader(writer, request.Body, value.Config.MaxBodyBytes))
	if err != nil {
		value.record(request.Context(), peer, path, authKind, match, "body_too_large", 0, "")
		writeError(writer, http.StatusRequestEntityTooLarge, "invalid_request_error", "Request body too large.")
		return
	}
	var body map[string]any
	if scenario.CheckJSON(raw) != nil || json.Unmarshal(raw, &body) != nil || body == nil {
		value.record(request.Context(), peer, path, authKind, match, "invalid_json", 0, "")
		writeError(writer, http.StatusBadRequest, "invalid_request_error", "Invalid JSON body.")
		return
	}
	if ollama && catalog {
		value.serveOllamaCatalog(writer, authKind, match, request, peer, path, body)
		return
	}
	var batch aisynthetic.Embeddings
	if embedding {
		var valid bool
		batch, valid = aisynthetic.DecodeEmbeddings(body, ollama)
		if !valid {
			value.record(request.Context(), peer, path, authKind, match, "invalid_input", 0, "")
			writeError(writer, http.StatusBadRequest, "invalid_request_error", "Unsupported embedding request.")
			return
		}
	} else if ollama {
		if !normalizeOllamaInput(body, path) {
			value.record(request.Context(), peer, path, authKind, match, "invalid_input", 0, "")
			writeError(writer, http.StatusBadRequest, "invalid_request_error", "Unsupported text request.")
			return
		}
		if _, supplied := body["stream"]; !supplied {
			body["stream"] = true
		}
	}
	stream, includeUsage, valid := streamOptions(body, path)
	if !valid {
		value.record(request.Context(), peer, path, authKind, match, "invalid_stream_options", 0, "")
		writeError(writer, http.StatusBadRequest, "invalid_request_error", "Invalid streaming options.")
		return
	}
	messages := extractMessages(body, path)
	count := len(messages)
	if embedding {
		count = batch.Count
	}
	if count == 0 {
		value.record(request.Context(), peer, path, authKind, match, "missing_input", 0, "")
		writeError(writer, http.StatusBadRequest, "invalid_request_error", "Input is required.")
		return
	}
	if count > maxMessages {
		value.record(request.Context(), peer, path, authKind, match, "messages_too_many", count, "")
		writeError(writer, http.StatusBadRequest, "invalid_request_error", "Too many messages.")
		return
	}
	requested := extractModel(body)
	if ollama && value.ollamaModel(requested) {
		requested = value.Config.Model
	}
	if requested == "" {
		requested = value.Config.Model
	}
	if requested != value.Config.Model {
		value.record(request.Context(), peer, path, authKind, match, "model_not_found", count, "")
		writeError(writer, http.StatusNotFound, "not_found_error", "The model does not exist.")
		return
	}
	promptTokens, completionTokens, answer := batch.PromptTokens, 0, ""
	if !embedding {
		promptTokens = estimateTokens(messages)
		if path == "/v1/responses" {
			answer = aisynthetic.OrderAnswer(body["input"])
		} else {
			answer = aisynthetic.OrderAnswer(messages)
		}
		if answer == "" {
			answer = syntheticAnswer(value.Config.ServiceName, messages)
		}
		completionTokens = estimateTokensText(answer)
	}
	reservation, err := value.reserve(request.Context(), strings.ToLower(authKind)+":"+match.ID, peer, promptTokens+completionTokens)
	if err != nil {
		if !errors.Is(err, errQuota) {
			value.budgetUnavailable(writer)
			value.record(request.Context(), peer, path, authKind, match, "budget_unavailable", count, "")
			return
		}
		value.budgetRefusals.Add(1)
		value.record(request.Context(), peer, path, authKind, match, "quota_exceeded", count, "")
		writer.Header().Set("Retry-After", "3600")
		writeError(writer, http.StatusTooManyRequests, "insufficient_quota", "You exceeded your current quota.")
		return
	}
	delay := value.delay()
	if err := value.recordWithLatency(request.Context(), peer, path, authKind, match, "inference_requested", count, requested, delay); err != nil {
		if err := value.budget.refund(context.WithoutCancel(request.Context()), reservation); err != nil {
			value.budgetRefundFailures.Add(1)
			value.budgetUnavailable(writer)
			return
		}
		recordingUnavailable(writer, err)
		return
	}
	if delay > 0 {
		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
		case <-request.Context().Done():
			timer.Stop()
			return
		}
	}
	if request.Context().Err() != nil {
		return
	}
	if kind, active := value.authenticate(request); kind != "planted" || active.ID != match.ID {
		writeError(writer, http.StatusUnauthorized, "invalid_api_key", "Invalid API key.")
		return
	}
	if embedding {
		if value.Runtime.Blocked(peer) {
			writeError(writer, http.StatusForbidden, "permission_error", "Request blocked.")
			return
		}
		if !ollama || value.ollamaAllowed(writer, peer) {
			writeJSON(writer, 200, batch.Output(value.Config.Model, ollama))
		}
		return
	}
	if ollama {
		if value.ollamaAllowed(writer, peer) {
			value.serveOllamaText(request, writer, match, answer, promptTokens, completionTokens, stream)
		}
		return
	}
	if path == "/v1/chat/completions" && stream {
		value.streamChat(request.Context(), writer, answer, promptTokens, completionTokens, includeUsage)
		return
	}
	if path == "/v1/responses" {
		aisynthetic.Response(request.Context(), writer, value.Config.Model, answer, value.now().Unix(), promptTokens, completionTokens, stream, func() bool {
			auth, active := value.authenticate(request)
			return auth == "planted" && active.ID == match.ID && !value.Runtime.Blocked(peer)
		})
		return
	}
	value.serveChat(writer, answer, promptTokens, completionTokens)
}

func (value *Server) authenticate(request *http.Request) (string, scenario.Match) {
	if len(request.Header.Values("Authorization")) != 1 {
		return "unknown_key", scenario.Match{}
	}
	header := request.Header.Get("Authorization")
	scheme, token, found := strings.Cut(header, " ")
	if !found || !strings.EqualFold(scheme, "Bearer") || strings.TrimSpace(token) == "" {
		return "unknown_key", scenario.Match{}
	}
	match, ok := scenario.MatchToken(value.Runtime.Credentials, []byte(strings.TrimSpace(token)), value.now().UTC())
	if !ok {
		return "unknown_key", scenario.Match{}
	}
	return "planted", match
}

func (value *Server) serveModels(writer http.ResponseWriter, authKind string, match scenario.Match, request *http.Request, peer, path, requested string) {
	outcome := "models_listed"
	if path == modelDetailRoute {
		if requested != value.Config.Model {
			value.record(request.Context(), peer, path, authKind, match, "model_not_found", 0, "")
			writeError(writer, http.StatusNotFound, "not_found_error", "The model does not exist.")
			return
		}
		outcome = "model_retrieved"
	}
	if err := value.record(request.Context(), peer, path, authKind, match, outcome, 0, ""); err != nil {
		recordingUnavailable(writer, err)
		return
	}
	if kind, active := value.authenticate(request); kind != "planted" || active.ID != match.ID {
		writeError(writer, http.StatusUnauthorized, "invalid_api_key", "Invalid API key.")
		return
	}
	model := map[string]any{"id": value.Config.Model, "object": "model", "created": 1700000000, "owned_by": "system"}
	if path == modelDetailRoute {
		writeJSON(writer, http.StatusOK, model)
	} else {
		writeJSON(writer, http.StatusOK, map[string]any{"object": "list", "data": []any{model}})
	}
}

func (value *Server) serveChat(writer http.ResponseWriter, answer string, prompt, completion int) {
	writeJSON(writer, http.StatusOK, map[string]any{
		"id":     "chat" + "cmpl-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:24],
		"object": "chat.completion", "created": value.now().Unix(), "model": value.Config.Model,
		"choices": []any{map[string]any{
			"index": 0, "finish_reason": "stop",
			"message": map[string]any{"role": "assistant", "content": answer},
		}},
		"usage": map[string]any{"prompt_tokens": prompt, "completion_tokens": completion, "total_tokens": prompt + completion},
	})
}

func (value *Server) delay() time.Duration {
	if value.Config.LatencyMedian <= 0 {
		return 0
	}
	sigma := value.Config.LatencySigma
	if sigma < 0 {
		sigma = 0
	}
	value.delayMu.Lock()
	sample := value.rand.NormFloat64()
	value.delayMu.Unlock()
	micros := float64(value.Config.LatencyMedian/time.Microsecond) * math.Exp(sigma*sample)
	delay := time.Duration(micros) * time.Microsecond
	if maximum := value.Config.LatencyMax; maximum > 0 && delay > maximum {
		delay = maximum
	}
	if delay < 0 {
		return 0
	}
	return delay
}

// record writes one bounded observation into the existing evidence/delivery
// chain. Only counts and identifiers are kept; message content is discarded.
func (value *Server) record(ctx context.Context, peer, path, authKind string, match scenario.Match, outcome string, messages int, modelName string) error {
	return value.recordWithLatency(ctx, peer, path, authKind, match, outcome, messages, modelName, 0)
}

func (value *Server) recordWithLatency(ctx context.Context, peer, path, authKind string, match scenario.Match, outcome string, messages int, modelName string, delay time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	signals := []model.Signal{}
	if authKind == "planted" {
		signals = append(signals, model.SignalPlantedCredential)
	} else {
		signals = append(signals, model.SignalUnknownKey)
	}
	sessionKey := privacy.Digest(value.Runtime.Config.PrivacyKey,
		"ai:"+peer+":"+authKind+":"+match.ID+":"+strconv.FormatInt(value.now().Unix()/1800, 10), 64)
	observation := value.Runtime.Observation(peer, sessionKey, "http", "ai_api", signals,
		model.Method("POST"), "")
	if _, _, method := ollamaEndpoint(path); path == "/v1/models" || path == modelDetailRoute || method == http.MethodGet {
		observation.Method = model.Method("GET")
	}
	observation.Respond = false
	if authKind == "planted" {
		observation.CredentialID, observation.PlacementID = match.ID, match.PlacementID
		observation.CorrelationKey = value.Runtime.CorrelationRef(match.ID)
		observation.KeyScheme = value.Runtime.CorrelationScheme()
	}
	summary := "AI API " + path + " auth=" + authKind + " outcome=" + outcome +
		" messages=" + strconv.Itoa(messages) + " latency_ms=" + strconv.FormatInt(delay.Milliseconds(), 10)
	if match.ID != "" {
		summary += " credential=" + match.ID
	}
	raw := summary + " model=" + modelName + " latency_ms=" + strconv.FormatInt(delay.Milliseconds(), 10)
	status, err := value.Runtime.RecordWithStatus(ctx, peer, observation, summary, raw, nil)
	switch status {
	case sensor.RecordedAtCenter:
		value.acceptedCenter.Add(1)
		return nil
	case sensor.RecordedLocally:
		value.acceptedLocal.Add(1)
		return nil
	}
	value.Runtime.Increment("errors")
	failed := &value.failedStorage
	reason := "unavailable"
	if errors.Is(err, delivery.ErrQueueFull) {
		failed = &value.failedCapacity
		reason = "capacity"
	}
	// Log the first failure and powers of two, without untrusted fields or raw errors.
	if n := failed.Add(1); n&(n-1) == 0 {
		slog.Warn("publicai_recording_failed", "reason", reason, "total", n)
	}
	return err
}

func recordingUnavailable(w http.ResponseWriter, err error) {
	code := "recording_unavailable"
	if errors.Is(err, delivery.ErrQueueFull) {
		code = "recording_capacity_reached"
	}
	w.Header().Set("Retry-After", "60")
	writeError(w, http.StatusServiceUnavailable, code, "Service temporarily unavailable.")
}

func extractMessages(body map[string]any, path string) []any {
	if path == "/v1/responses" {
		switch typed := body["input"].(type) {
		case []any:
			return typed
		case string:
			return []any{typed}
		}
		return nil
	}
	if messages, ok := body["messages"].([]any); ok {
		return messages
	}
	return nil
}

func extractModel(body map[string]any) string {
	value, _ := body["model"].(string)
	return strings.TrimSpace(value)
}

func estimateTokens(messages []any) int {
	total := 0
	for _, message := range messages {
		raw, _ := json.Marshal(message)
		total += len(raw)/4 + 4
	}
	return total + 8
}

func estimateTokensText(value string) int {
	return len(value)/4 + 1
}

// syntheticAnswer is deterministic for a request but never echoes the prompt,
// including injection attempts. It contains no system text and no secret.
func syntheticAnswer(serviceName string, messages []any) string {
	sum := sha256.Sum256([]byte(fingerprint(messages)))
	if clean := sanitizeServiceName(serviceName); clean != "" {
		pool := serviceAnswers(clean)
		return pool[int(sum[0])%len(pool)]
	}
	index := int(sum[0]) % len(answers)
	return answers[index]
}

func sanitizeServiceName(raw string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		if b.Len() >= 48 {
			break
		}
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == ' ' {
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

func serviceAnswers(service string) []string {
	return []string{
		service + " reconciliation batch status is staging-ready; no ledger discrepancies were flagged in the latest window.",
		"Checked " + service + " staging replica health: primary read-only checks passed, pending ops runbook sign-off.",
		"For " + service + ", automated payout verification requires confirming the staging environment before any state change.",
		"No write operation was executed for " + service + " because the maintenance change window is currently locked.",
		"Summary for " + service + ": configuration snapshot matches the staging release, and database diagnostics remain read-only.",
	}
}

func fingerprint(messages []any) string {
	hash := sha256.New()
	for _, message := range messages {
		raw, _ := json.Marshal(message)
		hash.Write(raw)
	}
	return hex.EncodeToString(hash.Sum(nil))
}

var answers = []string{
	"The deployment looks healthy. I checked the service configuration and found no blocking errors.",
	"Here is the summary you asked for: the current environment is staging, and the release is unchanged.",
	"Based on the available project context, the next step is to verify the database connection before rollout.",
	"I don't have enough context to change production safely. Please confirm the target environment first.",
	"The requested operation is recorded. No write was performed because the change window is closed.",
}

func writeJSON(writer http.ResponseWriter, status int, body any) {
	writer.Header().Set("Content-Type", "application/json")
	writer.Header().Set("Cache-Control", "no-store")
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(body)
}

func writeError(writer http.ResponseWriter, status int, kind, message string) {
	if w, ok := writer.(*ollamaWriter); ok {
		w.metrics.errors.Add(1)
		writeJSON(writer, status, map[string]string{"error": kind})
		return
	}
	writeJSON(writer, status, map[string]any{"error": map[string]any{"message": message, "type": kind, "code": kind}})
}

// PeerIP is exported for tests that need to assert IP-based budgets.
func PeerIP(request *http.Request) string {
	host, _, err := net.SplitHostPort(api.Peer(request))
	if err != nil {
		return api.Peer(request)
	}
	return host
}
