package sensor

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/privacy"
	"github.com/Coff0xc/sahara/internal/scenario"
)

// This endpoint is intentionally separate. A successful modern discover on
// /mcp would silently move existing auto clients away from their session-bound
// tools. Neither legacy tools nor shared identity are available here.
const (
	mcpMetaPrefix = "io.modelcontextprotocol/"
	mcpListen     = "subscriptions/listen"
)

type modernMCPCall struct {
	method, item string
	status       int
	response     rpcResult
	uris         []string
}

func (call *modernMCPCall) reject(status, code int, message string) {
	call.status = status
	call.response = rpcError(call.response.ID, code, message)
}

// Decode only the protocol sentinel encoding, never URL-unescape, case-fold
// or normalize a resource URI. All accepted names come from the local catalog.
func mcpModernName(raw string) (string, bool) {
	if len(raw) == 0 || len(raw) > 1024 {
		return "", false
	}
	if strings.HasPrefix(raw, "=?base64?") {
		if !strings.HasSuffix(raw, "?=") {
			return "", false
		}
		encoded := strings.TrimSuffix(strings.TrimPrefix(raw, "=?base64?"), "?=")
		b, err := base64.StdEncoding.Strict().DecodeString(encoded)
		return string(b), err == nil && len(b) != 0 && utf8.Valid(b)
	}
	for _, c := range raw {
		if c < 0x20 || c > 0x7e {
			return "", false
		}
	}
	return raw, true
}

func (call *modernMCPCall) metadata(r *http.Request, message rpcRequest) bool {
	mismatch := func() bool {
		call.reject(http.StatusBadRequest, -32020, "Header mismatch")
		return false
	}
	var params, meta map[string]json.RawMessage
	var version string
	if json.Unmarshal(message.Params, &params) != nil || json.Unmarshal(params["_meta"], &meta) != nil ||
		json.Unmarshal(meta[mcpMetaPrefix+"protocolVersion"], &version) != nil || version == "" || len(version) > 64 ||
		len(r.Header.Values("Mcp-Protocol-Version")) != 1 || r.Header.Get("Mcp-Protocol-Version") != version ||
		len(r.Header.Values("Mcp-Method")) != 1 || r.Header.Get("Mcp-Method") != message.Method ||
		len(r.Header.Values("Mcp-Session-Id")) != 0 || len(r.Header.Values("Last-Event-ID")) != 0 {
		return mismatch()
	}
	if version != mcpReadOnlyVersion {
		if _, err := time.Parse("2006-01-02", version); err != nil {
			return mismatch()
		}
		call.reject(http.StatusBadRequest, -32022, "Unsupported protocol version")
		call.response.Error.Data = map[string]any{"requested": version, "supported": []string{mcpReadOnlyVersion}}
		return false
	}
	named := ""
	switch message.Method {
	case "resources/read":
		named = "uri"
	case "tools/call", "prompts/get":
		named = "name"
	}
	if named != "" {
		var body string
		name, ok := mcpModernName(r.Header.Get("Mcp-Name"))
		if !ok || len(r.Header.Values("Mcp-Name")) != 1 || json.Unmarshal(params[named], &body) != nil || name != body {
			return mismatch()
		}
	} else if len(r.Header.Values("Mcp-Name")) != 0 {
		return mismatch()
	}
	var capabilities map[string]json.RawMessage
	if json.Unmarshal(meta[mcpMetaPrefix+"clientCapabilities"], &capabilities) != nil || capabilities == nil {
		call.reject(http.StatusOK, -32602, "Client capabilities required")
		return false
	}
	if raw, ok := meta[mcpMetaPrefix+"clientInfo"]; ok {
		var info struct{ Name, Version string }
		if json.Unmarshal(raw, &info) != nil || info.Name == "" || info.Version == "" || len(info.Name) > 128 || len(info.Version) > 128 {
			call.reject(http.StatusOK, -32602, "Invalid client info")
			return false
		}
	}
	if raw, ok := meta["progressToken"]; ok {
		if _, _, valid := parseRPCID(raw); !valid {
			call.reject(http.StatusOK, -32602, "Invalid progress token")
			return false
		}
	}
	return true
}

func (value *Runtime) modernCall(r *http.Request, raw []byte) modernMCPCall {
	call := modernMCPCall{status: http.StatusOK, response: rpcResult{JSONRPC: "2.0"}}
	var message rpcRequest
	if !utf8.Valid(raw) || !json.Valid(raw) {
		call.reject(http.StatusBadRequest, -32700, "Parse error")
		return call
	}
	if scenario.CheckJSON(raw) != nil || !decodeParams(raw, &message) || message.JSONRPC != "2.0" || message.Method == "" {
		call.reject(http.StatusBadRequest, -32600, "Invalid request")
		return call
	}
	call.method = safeMethod(message.Method)
	id, present, valid := parseRPCID(message.ID)
	if !present || !valid || strings.HasPrefix(message.Method, "notifications/") {
		call.reject(http.StatusBadRequest, -32600, "Request id required")
		return call
	}
	call.response.ID = id
	if !call.metadata(r, message) {
		return call
	}
	result := map[string]any{}
	switch message.Method {
	case "server/discover":
		if !decodeParams(message.Params, &mcpMeta{}) {
			call.reject(http.StatusOK, -32602, "Invalid parameters")
			return call
		}
		result["supportedVersions"] = []string{mcpReadOnlyVersion}
		result["capabilities"] = map[string]any{
			"resources": map[string]bool{"subscribe": true, "listChanged": false},
			"prompts":   map[string]bool{"listChanged": false},
		}
		result["_meta"] = map[string]any{mcpMetaPrefix + "serverInfo": map[string]string{"name": value.Persona.Service, "version": value.Persona.Build}}
	case "resources/list", "resources/templates/list", "resources/read", "prompts/list", "prompts/get":
		data, name, code, why := value.mcpCatalog(message.Method, message.Params)
		call.item = name
		if code != 0 {
			// Resource-not-found -32002 is reserved for older revisions.
			call.reject(http.StatusOK, -32602, why)
			return call
		}
		result = data
	case mcpListen:
		var p struct {
			mcpMeta
			Notifications *struct {
				Resources            []string `json:"resourceSubscriptions"`
				ToolsListChanged     bool     `json:"toolsListChanged"`
				PromptsListChanged   bool     `json:"promptsListChanged"`
				ResourcesListChanged bool     `json:"resourcesListChanged"`
			} `json:"notifications"`
		}
		if !decodeParams(message.Params, &p) || p.Notifications == nil || len(p.Notifications.Resources) > 3 {
			call.reject(http.StatusOK, -32602, "Invalid notification filter")
			return call
		}
		var seen mcpSelection
		for _, uri := range p.Notifications.Resources {
			bit, _, code, _ := value.mcpKnownResource(uri)
			if code != 0 {
				call.reject(http.StatusOK, -32602, "Resource not found")
				return call
			}
			if seen&bit == 0 {
				seen |= bit
				call.uris = append(call.uris, uri)
			}
		}
		result["_meta"] = map[string]any{mcpMetaPrefix + "subscriptionId": id}
	default:
		call.reject(http.StatusNotFound, -32601, "Method not found")
		return call
	}
	if message.Method != "prompts/get" && message.Method != mcpListen {
		// Changing availability and policy must not be masked by cached
		// discovery, resource or prompt content.
		result["ttlMs"] = 0
		result["cacheScope"] = "private"
	}
	result["resultType"] = "complete"
	call.response.Result = result
	return call
}

func (value *Runtime) serveMCPReadOnly(w http.ResponseWriter, r *http.Request, raw []byte, peer, peerRef string, passive bool) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Add("Vary", "Accept")
	if len(r.Header.Values("Origin")) != 0 {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	// Each independently admitted request has a new observation key. Never
	// derive a conversation identity from client metadata or an RPC ID.
	observation := value.Observation(peer, privacy.Digest(value.Config.PrivacyKey, "mcp-readonly:"+newMCPCursor(), 64), "http", "unknown", nil, "POST", "")
	observation.Respond = false
	if passive {
		observation.Passive = true
		sealed, err := evidence.Capture(value.Config.EvidenceKey, peer, "http", "POST "+mcpReadOnlyPath, "", observation.EventID, observation.SensorID, nil)
		if err != nil {
			value.HTTPPassiveCaptureFailures.Add(1)
		} else {
			observation.Evidence = sealed
			value.queuePassiveHTTP(r.Context(), observation)
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if len(r.Header.Values("Content-Type")) != 1 || err != nil || media != "application/json" {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	if _, ok := negotiateMCP(strings.Join(r.Header.Values("Accept"), ",")); !ok {
		w.WriteHeader(http.StatusNotAcceptable)
		return
	}
	call := value.modernCall(r, raw)
	listen := call.method == mcpListen && call.response.Error == nil
	release := value.mcpSessions.reserveModern(peerRef, listen)
	if release == nil {
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	defer release()

	summary := "POST " + mcpReadOnlyPath + " method=" + safeMethod(call.method)
	if call.item != "" {
		summary += " item=" + printableName(call.item)
	}
	if call.response.Error != nil {
		summary += " error=" + strconv.Itoa(call.response.Error.Code)
	}
	value.mcpSessions.usage.operation(call.method, call.response.Error != nil)
	record, err := value.RecordWithStatus(r.Context(), peer, observation, summary, "", nil)
	value.mcpSessions.usage.admission(record)
	if err != nil {
		value.recordFailure(err)
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	if value.BlockedRef(peerRef) {
		value.BlockedCount.Add(1)
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if r.Context().Err() != nil || value.Paused() {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	usage := &value.mcpSessions.modern
	if call.response.Error != nil {
		usage.rejected.Add(1)
	} else {
		usage.accepted.Add(1)
	}
	if !listen {
		writeRPC(w, call.status, call.response)
		return
	}
	value.modernListen(w, r, peerRef, call)
}

// A modern subscription is confined to this POST. Closing it is cancellation.
// No session table, cross-stream cursor, cached response or background worker.
func (value *Runtime) modernListen(w http.ResponseWriter, r *http.Request, peerRef string, call modernMCPCall) {
	ctx, cancel := context.WithTimeout(r.Context(), mcpFeedLifetime)
	defer cancel()
	usage := &value.mcpSessions.modern
	ready := func() bool { return !value.Paused() && !value.BlockedRef(peerRef) }
	write := mcpEventWriter(w, r, ctx, &usage.failed, ready)
	if write == nil {
		return
	}
	send := func(data any) bool {
		raw, err := json.Marshal(data)
		return err == nil && write("event: message\ndata: "+string(raw)+"\n\n")
	}
	notify := func(method string, params map[string]any) bool {
		params["_meta"] = map[string]any{mcpMetaPrefix + "subscriptionId": call.response.ID}
		return send(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
	}
	window := value.now().Unix() / 60
	honored := map[string]any{}
	release := false
	if len(call.uris) > 0 {
		honored["resourceSubscriptions"] = call.uris
		for _, uri := range call.uris {
			if uri == mcpReleaseURI {
				release = true
			}
		}
	}
	deadline, _ := ctx.Deadline()
	finish := time.NewTimer(max(0, time.Until(deadline)-mcpFeedWriteLimit))
	defer finish.Stop()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if !notify("notifications/subscriptions/acknowledged", map[string]any{"notifications": honored}) {
		return
	}
	usage.acks.Add(1)
	tick := time.NewTicker(mcpFeedPoll)
	defer tick.Stop()
	heartbeat := time.Now().Add(mcpFeedHeartbeat)
	for len(honored) != 0 {
		select {
		case <-ctx.Done():
			return
		case <-finish.C:
			if send(call.response) {
				usage.completed.Add(1)
			}
			return
		case <-tick.C:
			if !ready() {
				return
			}
			if current := value.now().Unix() / 60; release && window != current {
				if !notify("notifications/resources/updated", map[string]any{"uri": mcpReleaseURI}) {
					return
				}
				usage.updates.Add(1)
				window = current
			}
			if !time.Now().Before(heartbeat) {
				if !write(": keepalive\n\n") {
					return
				}
				heartbeat = time.Now().Add(mcpFeedHeartbeat)
			}
		}
	}
	if send(call.response) {
		usage.completed.Add(1)
	}
}
