package sensor

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/delivery"
	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/narrative"
	"github.com/Coff0xc/sahara/internal/privacy"
	"github.com/Coff0xc/sahara/internal/scenario"
)

const maxProbeBody = 16 << 10

func (value *Runtime) Handler() http.Handler {
	return value.HTTPHandler(http.HandlerFunc(value.serveHTTP))
}

// HTTPHandler applies the node's source attribution and security headers to
// each HTTP adapter using this runtime, including PublicAI.
func (value *Runtime) HTTPHandler(next http.Handler) http.Handler {
	return api.SecureHeaders(value.trustedProxies.WrapRequired(next, value.requiredProxies))
}

func (value *Runtime) serveHTTP(writer http.ResponseWriter, request *http.Request) {
	clean := path.Clean("/" + request.URL.Path)
	peer := api.Peer(request)
	if clean == normalModelsPath || strings.HasPrefix(clean, normalModelsPath+"/") {
		value.serveNormalModel(writer, request, clean)
		return
	}
	if clean == "/_sensor/healthz" {
		if api.DirectLoopback(request) {
			value.health(writer, request)
			return
		}
		applyDecoyHeaders(writer)
		api.Text(writer, http.StatusNotFound, "The requested resource is not available.\n")
		return
	}
	applyDecoyHeaders(writer)
	peerRef := privacy.Digest(value.Config.PrivacyKey, peer, 24)
	if value.BlockedRef(peerRef) {
		value.BlockedCount.Add(1)
		value.Traffic.Reject("http")
		api.Text(writer, http.StatusForbidden, "Forbidden\n")
		return
	}
	if !value.Limiter.Allow(peerRef) {
		value.Traffic.Limit("http")
		writer.Header().Set("Retry-After", "60")
		api.Text(writer, http.StatusTooManyRequests, "Too many requests\n")
		return
	}
	if !value.acquireInflight() {
		value.Traffic.Limit("http")
		api.Error(writer, http.StatusServiceUnavailable, "concurrency_limit")
		return
	}
	defer value.Inflight.Add(-1)
	if request.ContentLength > maxProbeBody {
		api.Error(writer, http.StatusRequestEntityTooLarge, "request_too_large")
		return
	}
	if encoding := request.Header.Get("Content-Encoding"); encoding != "" && !strings.EqualFold(encoding, "identity") {
		api.Error(writer, http.StatusUnsupportedMediaType, "unsupported_content_encoding")
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), 8*time.Second)
	defer cancel()
	request = request.WithContext(ctx)
	if value.serveSwarm(writer, request, clean, peer) {
		return
	}
	if (clean == narrative.ReviewPage || clean == narrative.ReviewJSON) && value.serveReviewStatus(writer, request, clean, peer) {
		return
	}
	raw, err := io.ReadAll(io.LimitReader(request.Body, maxProbeBody+1))
	if err != nil {
		api.Error(writer, http.StatusBadRequest, "invalid_request")
		return
	}
	if len(raw) > maxProbeBody {
		api.Error(writer, http.StatusRequestEntityTooLarge, "request_too_large")
		return
	}
	redactBody := clean == "/api/v2/auth/login" || clean == "/mcp" || fulfillmentPath(clean)
	passive := value.Paused()
	if clean == mcpReadOnlyPath && value.Config.MCPEnabled {
		value.serveMCPReadOnly(writer, request, raw, peer, peerRef, passive)
		return
	}
	if value.Config.HTTPJobEnabled && value.serveJob(writer, request, clean, raw, peer) {
		return
	}
	if !passive && value.Config.MCPEnabled && clean == "/mcp" {
		value.ServeMCP(writer, request, raw, peer)
		return
	}
	if !passive {
		if pack := value.ActiveNarrative(); pack != nil {
			if match, handled := pack.Handle(request.Method, clean, request.URL.RawQuery, request.Header); handled {
				value.serveNarrative(writer, request, clean, raw, peer, pack, match)
				return
			}
		}
	}
	userAgent := boundedHeader(request.UserAgent(), 256)
	bodyForIntent := string(raw)
	if redactBody {
		bodyForIntent = ""
	}
	target, signals, canary := privacy.HTTPIntent(clean, request.URL.RawQuery, bodyForIntent, userAgent, value.Persona)
	signals = markHTTP(request, bodyForIntent, signals, value.indicators.Load())
	authKind := "absent"
	var planted scenario.Match
	if presented := presentedAuthorization(boundedHeader(request.Header.Get("Authorization"), 256)); len(presented) > 0 {
		if match, ok := scenario.MatchToken(value.Credentials, presented, time.Now().UTC()); ok {
			planted, authKind = match, "planted"
			signals = append(signals, model.SignalPlantedCredential)
		} else {
			authKind = "unmatched"
		}
	}
	sessionKey := privacy.HTTPGroup(value.Config.PrivacyKey, peer, userAgent, time.Now())
	method := model.Method("OTHER")
	switch request.Method {
	case http.MethodGet:
		method = model.Method("GET")
	case http.MethodPost:
		method = model.Method("POST")
	case http.MethodHead:
		method = model.Method("HEAD")
	}
	correlationKey := value.CorrelationRef(planted.ID)
	observation := value.Observation(peer, sessionKey, "http", target, signals, method, canary)
	observation.Respond = !passive
	observation.Passive = passive
	observation.CorrelationKey = correlationKey
	if correlationKey != "" {
		observation.KeyScheme = value.CorrelationScheme()
	}
	observation.CredentialID, observation.PlacementID = planted.ID, planted.PlacementID
	if strings.HasPrefix(clean, "/lures/") && len(clean) == 39 {
		observation.Target = "managed_decoy"
		observation.DecoyLocator = clean
	}
	queryKeys := make([]string, 0, 20)
	for key := range request.URL.Query() {
		if len(queryKeys) == 20 {
			break
		}
		queryKeys = append(queryKeys, key)
	}
	summary := request.Method + " " + clean + " query keys: " + strings.Join(queryKeys, ",")
	if authKind != "absent" {
		summary += " auth_kind=" + authKind
	}
	if planted.ID != "" {
		summary += " credential=" + planted.ID
	}
	captureInput := request.Method + " " + safeURL(request) + "\n" + userAgent
	if !redactBody {
		captureInput += "\n" + string(raw)
	}
	sealed, captureErr := evidence.Capture(value.Config.EvidenceKey, peer, "http", summary, captureInput,
		observation.EventID, observation.SensorID, nil)
	if captureErr != nil {
		value.Increment("errors")
		if passive {
			value.HTTPPassiveCaptureFailures.Add(1)
		}
		api.Error(writer, http.StatusServiceUnavailable, "evidence_unavailable")
		return
	}
	observation.Evidence = sealed
	if passive {
		value.queuePassiveHTTP(request.Context(), observation)
		api.Text(writer, http.StatusServiceUnavailable, "Service temporarily unavailable\n")
		return
	}
	reply, err := value.Deliver(request.Context(), observation)
	if err != nil {
		value.Increment("errors")
		value.recordFailure(err)
		api.Text(writer, http.StatusServiceUnavailable, "Service temporarily unavailable\n")
		return
	}
	reply.Body = value.withWorkflowEntry(writer, clean, request, reply.Status, reply.MediaType, reply.Body)
	writer.Header().Set("Content-Type", reply.MediaType+"; charset=utf-8")
	writer.Header().Set("Content-Length", strconv.Itoa(len(reply.Body)))
	writer.WriteHeader(reply.Status)
	if request.Method == http.MethodHead {
		value.reportDelivery(request.Context(), observation, "write_succeeded")
		return
	}
	_, writeErr := io.WriteString(writer, reply.Body)
	if writeErr != nil && !errors.Is(writeErr, context.Canceled) {
		slog.Debug("sensor_response_write_failed", "component", "sensor")
		return
	}
	if writeErr == nil {
		value.reportDelivery(request.Context(), observation, "write_succeeded")
	}
}

func (value *Runtime) queuePassiveHTTP(ctx context.Context, observation model.Observation) {
	// Persist the observation without waiting for the control plane. Respond
	// remains false and Passive stays true on replay, even after activation.
	if err := value.Outbox.Put(ctx, observation); err != nil {
		value.Increment("errors")
		value.HTTPPassiveQueueFailures.Add(1)
		if errors.Is(err, delivery.ErrQueueFull) {
			value.HTTPPassiveQueueFull.Add(1)
		}
		value.LastError.Store(safeError(err))
		slog.Warn("http_passive_capture_not_queued", "component", "sensor", "error_class", safeError(err))
	} else {
		value.HTTPPassiveQueued.Add(1)
	}
}

func (value *Runtime) serveNarrative(writer http.ResponseWriter, request *http.Request, clean string, raw []byte, peer string, pack *narrative.Pack, match narrative.Match) {
	asset := prepareAsset(request, match)
	if asset != nil {
		match.Status = asset.status
	}
	userAgent := boundedHeader(request.UserAgent(), 256)
	bodyForIntent := string(raw)
	if match.RedactBody {
		bodyForIntent = ""
	}
	_, intentSignals, _ := privacy.HTTPIntent(clean, request.URL.RawQuery, bodyForIntent, userAgent, value.Persona)
	signals := markHTTP(request, bodyForIntent, mergeUniqueSignals(match.Signals, intentSignals), value.indicators.Load())

	authKind := "absent"
	var planted scenario.Match
	if presented := presentedAuthorization(boundedHeader(request.Header.Get("Authorization"), 256)); len(presented) > 0 {
		if m, ok := scenario.MatchToken(value.Credentials, presented, time.Now().UTC()); ok {
			planted, authKind = m, "planted"
			signals = mergeUniqueSignals(signals, []model.Signal{model.SignalPlantedCredential})
		} else {
			authKind = "unmatched"
		}
	}
	if len(signals) > 7 {
		signals = signals[:7]
	}

	sessionKey := privacy.HTTPGroup(value.Config.PrivacyKey, peer, userAgent, time.Now())
	method := model.Method("OTHER")
	switch request.Method {
	case http.MethodGet:
		method = model.Method("GET")
	case http.MethodPost:
		method = model.Method("POST")
	case http.MethodHead:
		method = model.Method("HEAD")
	}

	correlationKey := value.CorrelationRef(planted.ID)
	observation := value.Observation(peer, sessionKey, "http", match.Target, signals, method, "")
	observation.Respond = false
	// A single GET can present one credential and generate material for others.
	// HEAD has no body. Never infer a disclosure from the session's first key.
	if method == "GET" && match.Status == http.StatusOK {
		for _, material := range [][2]string{{match.DisclosedCredentialID, match.DisclosedPlacement}, {match.SSHCredentialID, match.SSHPlacement}} {
			key := value.CorrelationRef(material[0])
			if key == "" || material[1] == "" {
				continue
			}
			if len(observation.Disclosures) > 0 && material[0] == observation.Disclosures[0].CredentialID {
				continue
			}
			observation.Disclosures = append(observation.Disclosures, model.Disclosure{CredentialID: material[0], PlacementID: material[1], CorrelationKey: key, KeyScheme: value.CorrelationScheme()})
		}
	}
	observation.CorrelationKey = correlationKey
	if correlationKey != "" {
		observation.KeyScheme = value.CorrelationScheme()
	}
	observation.CredentialID, observation.PlacementID = planted.ID, planted.PlacementID

	summary := request.Method + " " + clean + " narrative=" + pack.Profile() +
		" stage=" + match.Stage + " status=" + strconv.Itoa(match.Status)
	if match.Role != "" {
		summary += " role=" + match.Role
	}
	if match.Audience != "" {
		summary += " audience=" + match.Audience
	}
	if method == "GET" && match.DisclosedPlacement != "" {
		summary += " disclosed_placement=" + match.DisclosedPlacement
	}
	if method == "GET" && match.DisclosedCredentialID != "" {
		summary += " disclosed_credential=" + match.DisclosedCredentialID
	}
	if authKind != "absent" {
		summary += " auth_kind=" + authKind
	}
	if planted.ID != "" {
		summary += " credential=" + planted.ID
	}

	captureInput := request.Method + " " + safeURL(request) + "\n" + userAgent
	if !match.RedactBody && clean != "/api/v2/auth/login" && len(raw) > 0 {
		captureInput += "\n" + string(raw)
	}
	sealed, captureErr := evidence.Capture(value.Config.EvidenceKey, peer, "http", summary, captureInput,
		observation.EventID, observation.SensorID, nil)
	if captureErr != nil {
		value.Increment("errors")
		api.Error(writer, http.StatusServiceUnavailable, "evidence_unavailable")
		return
	}
	observation.Evidence = sealed

	reply, err := value.Deliver(request.Context(), observation)
	if err != nil {
		value.Increment("errors")
		value.recordFailure(err)
		api.Text(writer, http.StatusServiceUnavailable, "Service temporarily unavailable\n")
		return
	}
	if reply.Status == http.StatusServiceUnavailable && reply.Source == "fallback" {
		api.Text(writer, http.StatusServiceUnavailable, "Service temporarily unavailable\n")
		return
	}

	writer.Header().Set("X-Robots-Tag", "noindex")
	if asset != nil {
		if err := asset.send(writer); err != nil && !errors.Is(err, context.Canceled) {
			slog.Debug("sensor_response_write_failed", "component", "sensor")
		}
		return
	}
	if match.CacheControl != "" {
		writer.Header().Set("Cache-Control", match.CacheControl)
	}
	if strings.HasPrefix(match.ContentType, "text/html") {
		writer.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; connect-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	}
	if match.Status == http.StatusMethodNotAllowed {
		if match.Target == "login" && match.Stage == "l0_login_post" {
			writer.Header().Set("Allow", http.MethodPost)
		} else {
			writer.Header().Set("Allow", "GET, HEAD")
		}
	}
	match.Body = value.withWorkflowEntry(writer, clean, request, match.Status, match.ContentType, match.Body)
	writer.Header().Set("Content-Type", match.ContentType)
	writer.Header().Set("Content-Length", strconv.Itoa(len(match.Body)))
	writer.WriteHeader(match.Status)
	if request.Method == http.MethodHead {
		return
	}
	if _, writeErr := io.WriteString(writer, match.Body); writeErr != nil && !errors.Is(writeErr, context.Canceled) {
		slog.Debug("sensor_response_write_failed", "component", "sensor")
	}
}

func mergeUniqueSignals(base, extra []model.Signal) []model.Signal {
	seen := make(map[model.Signal]bool, len(base)+len(extra))
	out := make([]model.Signal, 0, len(base)+len(extra))
	for _, list := range [][]model.Signal{base, extra} {
		for _, s := range list {
			if s == "" || seen[s] {
				continue
			}
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// reportDelivery advances a managed-decoy hit to write_succeeded. It records
// only that the process finished writing bytes, never that a client read them.
// A control outage loses the receipt; it does not block or retry the response.
func (value *Runtime) reportDelivery(ctx context.Context, observation model.Observation, state string) {
	if observation.Target != "managed_decoy" {
		return
	}
	body, err := json.Marshal(map[string]string{"event_id": observation.EventID.String(), "delivery_state": state})
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if _, err := value.controlRequest(ctx, http.MethodPost, "/internal/v1/delivery", body); err != nil {
		slog.Debug("decoy_delivery_receipt_failed", "component", "sensor", "error_class", safeError(err))
	}
}

func safeURL(request *http.Request) string {
	copy := *request.URL
	copy.User = nil
	copy.Fragment = ""
	return copy.String()
}

func (value *Runtime) health(writer http.ResponseWriter, request *http.Request) {
	pending, err := value.Outbox.Pending(request.Context())
	if err != nil {
		api.JSON(writer, http.StatusServiceUnavailable, map[string]any{"status": "unavailable"})
		return
	}
	stats, err := value.Outbox.Stats(request.Context())
	if err != nil {
		api.JSON(writer, http.StatusServiceUnavailable, map[string]any{"status": "unavailable"})
		return
	}
	healthy := pending == 0 && value.Healthy()
	status := "ok"
	code := http.StatusOK
	if !healthy {
		status, code = "degraded", http.StatusServiceUnavailable
	}
	report := map[string]any{"status": status, "pending": pending, "queue": stats,
		"policy_source": value.PolicySource(), "control_fresh": value.ControlFresh(),
		"local_readonly_models": map[string]any{"version": 1, "path": normalModelsPath, "scope": "loopback", "models": value.localModels()},
		"http_passive": map[string]uint64{
			"queued": value.HTTPPassiveQueued.Load(), "queue_failures": value.HTTPPassiveQueueFailures.Load(),
			"queue_full": value.HTTPPassiveQueueFull.Load(), "capture_failures": value.HTTPPassiveCaptureFailures.Load(),
		},
	}
	if value.Config.MCPEnabled {
		now := value.now().Unix()
		report["mcp"] = value.mcpSessions.status(now)
		report["mcp_session_capacity"] = value.mcpSessions.capacityStatus(now)
		report["mcp_readonly"] = map[string]any{
			"path": mcpReadOnlyPath, "protocol_version": mcpReadOnlyVersion,
			"read_only": true, "tools": false, "subscriptions": true, "resumable": false,
		}
	}
	if value.LureReport != nil {
		if lures := value.LureReport(); len(lures) > 0 {
			report["lure_protocols"] = lures
		}
	}
	api.JSON(writer, code, report)
}

func boundedHeader(value string, limit int) string {
	raw := []byte(strings.ToValidUTF8(value, "\uFFFD"))
	if limit <= 0 {
		return ""
	}
	if len(raw) > limit {
		raw = raw[:limit]
	}
	for len(raw) > 0 {
		r, size := utf8.DecodeLastRune(raw)
		if r != utf8.RuneError || size > 1 {
			break
		}
		raw = raw[:len(raw)-1]
	}
	return string(raw)
}

func presentedAuthorization(header string) []byte {
	scheme, rest, ok := strings.Cut(header, " ")
	if !ok {
		return nil
	}
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return nil
	}
	switch strings.ToLower(scheme) {
	case "bearer":
		return []byte(rest)
	case "basic":
		raw, err := base64.StdEncoding.DecodeString(rest)
		if err != nil {
			return nil
		}
		_, password, found := strings.Cut(string(raw), ":")
		if !found || password == "" {
			return nil
		}
		return []byte(password)
	default:
		return nil
	}
}

const decoyServer = "nginx/1.22.1"

func applyDecoyHeaders(writer http.ResponseWriter) {
	writer.Header().Set("Server", decoyServer)
	writer.Header().Set("Cache-Control", "no-store")
	writer.Header().Set("X-Content-Type-Options", "nosniff")
	writer.Header().Set("Referrer-Policy", "no-referrer")
	writer.Header().Set("X-Frame-Options", "DENY")
	writer.Header().Set("Content-Security-Policy", "default-src 'none'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
}

func (value *Runtime) acquireInflight() bool {
	for {
		current := value.Inflight.Load()
		if current >= 64 {
			return false
		}
		if value.Inflight.CompareAndSwap(current, current+1) {
			return true
		}
	}
}
