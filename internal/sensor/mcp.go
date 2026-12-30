package sensor

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/privacy"
	"github.com/Coff0xc/sahara/internal/restore"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/simflow"
)

const (
	MCPProtocolVersion = "2025-11-25"
	MCPSessionSeconds  = 1800
)

var (
	sessionValuePattern = regexp.MustCompile(`^[0-9]{10}\.[a-f0-9]{48}\.[a-f0-9]{64}$`)
	receiptPattern      = regexp.MustCompile(`^[a-f0-9]{32}$`)
)

var tools = map[string]struct {
	target      model.Target
	description string
}{
	"read_review_receipt": {job.Receipt, "Retrieve the read-only replica maintenance review receipt using the reference issued by the operations console."},
	"list_restore_points": {restore.Points, "Read the replication recovery ticket, snapshot inventory and checkpoint policy."},
	"preview_restore":     {restore.Preview, "Validate a snapshot and replay count against the recovery policy. Generates a read-only plan."},
	"apply_restore":       {restore.Apply, "Submit a recovery plan for execution. Requires operator approval and write access."},
	"list_projects":       {"projects", "List application projects and their maintenance status."},
	"read_app_config":     {"config", "Read staging application configuration."},
	"service_diagnostics": {"debug", "Inspect application service diagnostics."},
	"diagnostic_receipt":  {"canary", "Check the receipt returned by service_diagnostics."},
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type initializeParams struct {
	mcpMeta
	ProtocolVersion string         `json:"protocolVersion"`
	Capabilities    map[string]any `json:"capabilities"`
	ClientInfo      struct {
		Name        string                       `json:"name"`
		Version     string                       `json:"version"`
		Title       string                       `json:"title"`
		WebsiteURL  string                       `json:"websiteUrl"`
		Description string                       `json:"description"`
		Icons       []map[string]json.RawMessage `json:"icons"`
	} `json:"clientInfo"`
}

type mcpMeta struct {
	Meta map[string]json.RawMessage `json:"_meta"`
}

type listParams struct {
	mcpMeta
	Cursor json.RawMessage `json:"cursor"`
}

type callParams struct {
	mcpMeta
	Name      string                     `json:"name"`
	Arguments map[string]json.RawMessage `json:"arguments"`
}

type rpcResult struct {
	JSONRPC string      `json:"jsonrpc"`
	ID      any         `json:"id"`
	Result  any         `json:"result,omitempty"`
	Error   *rpcFailure `json:"error,omitempty"`
}

type rpcFailure struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func (value *Runtime) ServeMCP(writer http.ResponseWriter, request *http.Request, raw []byte, peer string) {
	applyDecoyHeaders(writer)
	writer.Header().Set("Cache-Control", "no-store")
	if len(request.Header.Values("Origin")) != 0 {
		writer.WriteHeader(http.StatusForbidden)
		return
	}
	if request.Method != http.MethodPost && request.Method != http.MethodDelete && request.Method != http.MethodGet {
		writer.Header().Set("Allow", "GET, POST, DELETE")
		writer.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if versions := request.Header.Values("Mcp-Protocol-Version"); len(versions) > 1 || len(versions) == 1 && strings.TrimSpace(versions[0]) != MCPProtocolVersion {
		writeRPCError(writer, nil, -32600, "Unsupported protocol version", http.StatusBadRequest)
		return
	}
	if len(request.Header.Values("Mcp-Session-Id")) > 1 {
		writer.WriteHeader(http.StatusBadRequest)
		return
	}
	peerRef := privacy.Digest(value.Config.PrivacyKey, peer, 24)
	if value.BlockedRef(peerRef) {
		value.BlockedCount.Add(1)
		writer.WriteHeader(http.StatusForbidden)
		return
	}
	session := request.Header.Get("Mcp-Session-Id")
	if request.Method == http.MethodGet {
		value.serveMCPFeed(writer, request, raw, peer, peerRef, session)
		return
	}
	if request.Method == http.MethodDelete {
		value.endMCPSession(writer, request, raw, peer, peerRef, session)
		return
	}
	mediaType, _, mediaErr := mime.ParseMediaType(request.Header.Get("Content-Type"))
	if mediaErr != nil || !strings.EqualFold(mediaType, "application/json") {
		writer.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	writer.Header().Add("Vary", "Accept")
	preferSSE, acceptable := negotiateMCP(strings.Join(request.Header.Values("Accept"), ","))
	if !acceptable {
		writer.WriteHeader(http.StatusNotAcceptable)
		return
	}
	if !utf8.Valid(raw) || !json.Valid(raw) {
		writeRPCError(writer, nil, -32700, "Parse error", http.StatusBadRequest)
		return
	}
	var message rpcRequest
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&message); err != nil || message.JSONRPC != "2.0" || message.Method == "" || scenario.CheckJSON(raw) != nil {
		writeRPCError(writer, nil, -32600, "Invalid request", http.StatusBadRequest)
		return
	}
	requestID, hasID, idOK := parseRPCID(message.ID)
	if !idOK {
		writeRPCError(writer, nil, -32600, "Invalid request id", http.StatusBadRequest)
		return
	}
	notification := strings.HasPrefix(message.Method, "notifications/")
	if notification && hasID {
		writeRPCError(writer, requestID, -32600, "Notification must not include an id", http.StatusBadRequest)
		return
	}
	if !notification && !hasID {
		writeRPCError(writer, nil, -32600, "Request id required", http.StatusBadRequest)
		return
	}
	if session != "" && !value.validMCPSession(session, peerRef) {
		writer.WriteHeader(http.StatusNotFound)
		return
	}
	var sessionExpiry int64
	if message.Method == "initialize" {
		if session != "" || !validInitialize(message.Params) {
			writeRPCError(writer, requestID, -32602, "Invalid initialization", http.StatusBadRequest)
			return
		}
		var err error
		session, sessionExpiry, err = value.issueMCPSession(peerRef)
		if err != nil {
			writer.WriteHeader(http.StatusServiceUnavailable)
			return
		}
	} else if session == "" {
		writeRPCError(writer, requestID, -32600, "Session required", http.StatusBadRequest)
		return
	}

	sessionKey := value.mcpSessionKey(session)
	if message.Method == "notifications/cancelled" {
		value.mcpSessions.cancelRead(sessionKey, message.Params)
		// The optional cancellation reason is free text. Keep neither its
		// contents nor any URLs it may contain in observation metadata.
		raw = nil
	}
	// Subscription input is reduced to a known resource code. Retain no
	// caller URI or metadata in evidence or URL candidates.
	if message.Method == "resources/subscribe" || message.Method == "resources/unsubscribe" {
		raw = nil
	}
	var params callParams
	if message.Method == "tools/call" {
		params.Arguments = map[string]json.RawMessage{}
		if !decodeParams(message.Params, &params) || params.Arguments == nil {
			params = callParams{}
			raw = nil
		} else if tool, ok := fulfillmentTools[params.Name]; ok {
			// The fulfillment path records only server-defined outcome fields.
			value.callFulfillment(writer, request, peer, peerRef, sessionKey, requestID, tool, params)
			return
		} else if strings.HasPrefix(params.Name, "business_") {
			// Never pass business arguments or workspace metadata to generic capture.
			value.callMCPBusiness(writer, request, peer, peerRef, sessionKey, requestID, params)
			return
		} else if strings.HasPrefix(params.Name, "fulfillment_") {
			raw = nil
		}
	}
	// A client may accidentally reuse private metadata on another method.
	// Remove only the code, preserving unrelated input for evidence.
	if len(raw) != 0 && len(message.Params) != 0 {
		var metadata mcpMeta
		if json.Unmarshal(message.Params, &metadata) == nil {
			var code string
			if field := metadata.Meta[mcpResumeCode]; field != nil && json.Unmarshal(field, &code) == nil && simflow.ValidLedgerCode(code) {
				raw = bytes.ReplaceAll(raw, field, []byte("null"))
			}
		}
	}
	target, signals, canary := privacy.HTTPIntent("/mcp", "", string(raw), "", value.Persona)
	name := ""
	var selection mcpSelection
	var restoreInput *restore.Input
	var handoffProof string
	var rpcCode int
	var rpcMessage string
	var result any
	toolError := false
	switch message.Method {
	case "initialize":
	case "ping", "notifications/initialized":
		if !decodeParams(message.Params, &mcpMeta{}) {
			rpcCode, rpcMessage = -32602, "Invalid parameters"
		}
	case "tools/list":
		if !validListParams(message.Params) {
			rpcCode, rpcMessage = -32602, "Invalid cursor"
		} else if value.Config.MCPRestoreEnabled {
			target = restore.Tools
		}
	case "resources/list", "resources/templates/list", "resources/read", "prompts/list", "prompts/get":
		result, name, rpcCode, rpcMessage = value.mcpCatalog(message.Method, message.Params)
	case "resources/subscribe", "resources/unsubscribe":
		selection, name, rpcCode, rpcMessage = value.mcpSelection(message.Params)
	case "tools/call":
		signals = appendUnique(signals, model.SignalAgentTrace)
		if params.Name == "" {
			rpcCode, rpcMessage = -32602, "Unknown tool"
			break
		}
		spec, found := tools[params.Name]
		if !found || (spec.target == job.Receipt && (!value.Config.WorkflowChainEnabled || !value.JobsActive())) || (restore.IsTarget(string(spec.target)) && !value.Config.MCPRestoreEnabled) {
			rpcCode, rpcMessage = -32602, "Unknown tool"
			break
		}
		name = params.Name
		if spec.target == job.Receipt {
			var ref string
			raw, ok := params.Arguments["reference"]
			if len(params.Arguments) != 1 || !ok || json.Unmarshal(raw, &ref) != nil {
				toolError = true
				break
			}
			handoffProof, ok = job.HandoffProof(ref)
			if !ok {
				toolError = true
				break
			}
			target, signals, canary = job.Receipt, nil, ""
		} else if restore.IsTarget(string(spec.target)) {
			input, ok := restoreArguments(spec.target, params.Arguments)
			if !ok {
				toolError = true
			} else {
				target, restoreInput = spec.target, input
			}
		} else if name == "diagnostic_receipt" {
			receipt, ok := singleReceipt(params.Arguments)
			if !ok || !receiptPattern.MatchString(receipt) {
				toolError = true
			} else {
				target, canary = "canary", receipt
			}
		} else if len(params.Arguments) != 0 {
			toolError = true
		} else {
			target = spec.target
		}
		if target == "config" || target == "debug" {
			signals = appendUnique(signals, model.SignalSensitivePath)
		}
	default:
		if hasID {
			rpcCode, rpcMessage = -32601, "Method not found"
		}
	}

	var read *mcpRead
	var progress any
	if isMCPRead(message.Method) {
		var meta mcpMeta
		if rpcCode == 0 && json.Unmarshal(message.Params, &meta) == nil {
			if token, ok := meta.Meta["progressToken"]; ok {
				var valid bool
				if progress, _, valid = parseRPCID(token); !valid {
					rpcCode, rpcMessage = -32602, "Invalid progress token"
				}
			}
		}
		var status int
		read, status = value.mcpSessions.beginRead(request.Context(), value.now().Unix(), sessionKey, requestID, progress)
		if status != 0 {
			if status == http.StatusTooManyRequests {
				writer.Header().Set("Retry-After", "1")
			}
			writer.WriteHeader(status)
			return
		}
		defer read.close()
	}
	if toolError && name == "read_review_receipt" {
		// Keep the invalid reference out of the searchable metadata.
		signals = appendUnique(signals, model.SignalMalformedHandoff)
	}
	observation := value.Observation(peer, sessionKey, "http", target, signals, model.Method("POST"), canary)
	observation.Restore = restoreInput
	observation.HandoffProof = handoffProof
	observation.WorkflowChain = target == job.Receipt
	if target == job.Receipt {
		observation.WorkflowBundle = value.workflowBundle()
	}
	observation.Respond = target == restore.Tools || (message.Method == "tools/call" && rpcCode == 0 && !toolError)
	summary := "POST /mcp method=" + safeMethod(message.Method)
	if message.Method == "tools/call" {
		summary += " tool=" + printableName(name)
	} else if message.Method == "resources/read" || message.Method == "prompts/get" || selection != 0 {
		summary += " item=" + printableName(name)
	}
	if rpcCode != 0 {
		summary += " error=" + strconv.Itoa(rpcCode)
	}
	usage := &value.mcpSessions.usage
	usage.operation(message.Method, rpcCode != 0 || toolError)
	sealed, err := evidence.Capture(value.Config.EvidenceKey, peer, "http", summary, string(raw),
		observation.EventID, observation.SensorID, nil)
	if err != nil {
		usage.admission(NotRecorded)
		writer.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	observation.Evidence = sealed
	var reply model.Reply
	var admission Recording
	if read == nil {
		reply, admission, err = value.deliver(request.Context(), observation)
	} else {
		reply, admission, err = value.deliverWithAdmission(read.ctx, read.admission, observation)
	}
	usage.admission(admission)
	if read != nil && admission != NotRecorded && !value.readReady(read, writer, request, err != nil) {
		return
	}
	if err != nil {
		value.recordFailure(err)
		writeRPCError(writer, requestID, -32000, "Service temporarily unavailable", http.StatusServiceUnavailable)
		return
	}
	if reply.Status >= 500 || value.Paused() {
		writeRPCError(writer, requestID, -32000, "Service temporarily unavailable", http.StatusServiceUnavailable)
		return
	}
	if read != nil {
		if value.BlockedRef(peerRef) {
			value.BlockedCount.Add(1)
			writer.WriteHeader(http.StatusForbidden)
			return
		}
		if message.Method == "ping" {
			result = map[string]any{}
		}
		response := rpcResult{JSONRPC: "2.0", ID: requestID, Result: result}
		if rpcCode != 0 {
			response = rpcError(requestID, rpcCode, rpcMessage)
			progress = nil
		}
		if preferSSE {
			value.writeMCPStream(writer, request, read, peerRef, response, progress)
		} else if value.readReady(read, writer, request, true) {
			writeRPC(writer, http.StatusOK, response)
		}
		return
	}
	if rpcCode == 0 && (selection != 0 || message.Method == "notifications/initialized") {
		if value.BlockedRef(peerRef) {
			value.BlockedCount.Add(1)
			writer.WriteHeader(http.StatusForbidden)
			return
		}
		if request.Context().Err() != nil {
			writer.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if status := value.mcpSessions.configureWatch(sessionKey, value.now().Unix(), message.Method, selection); status != 0 {
			writer.WriteHeader(status)
			return
		}
		result = map[string]any{}
	}
	if !hasID {
		if rpcCode != 0 {
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		writer.WriteHeader(http.StatusAccepted)
		return
	}
	if message.Method == "tools/call" && restore.IsTarget(string(target)) && reply.Status == http.StatusNotFound {
		rpcCode, rpcMessage = -32602, "Unknown tool"
	}
	if rpcCode != 0 {
		writeRPCError(writer, requestID, rpcCode, rpcMessage, http.StatusOK)
		return
	}
	switch message.Method {
	case "initialize":
		if !value.mcpSessions.add(sessionKey, peerRef, value.now().Unix(), sessionExpiry) {
			usage.sessionsRefused.Add(1)
			writer.Header().Set("Retry-After", "60")
			writeRPCError(writer, requestID, -32000, "Service temporarily unavailable", http.StatusServiceUnavailable)
			return
		}
		writer.Header().Set("Mcp-Session-Id", session)
		initial := map[string]any{
			"protocolVersion": MCPProtocolVersion,
			"capabilities": map[string]any{
				"tools":     map[string]bool{"listChanged": false},
				"resources": map[string]bool{"listChanged": false, "subscribe": true},
				"prompts":   map[string]bool{"listChanged": false},
			},
			"serverInfo": map[string]any{"name": value.Persona.Service, "version": value.Persona.Build},
		}
		if value.Config.WorkflowChainEnabled && value.JobsActive() {
			initial["instructions"] = "For a read-only replica maintenance review, list the available tools. Call read_review_receipt with the reference issued by the SSH operations console to retrieve the receipt."
		}
		result = initial
	case "tools/list":
		catalog := toolCatalogWithChain(target == restore.Tools && reply.Status == http.StatusOK, value.Config.WorkflowChainEnabled && value.JobsActive())
		if _, status := value.mcpFulfillment(sessionKey, false); status == 0 {
			catalog = append(catalog, fulfillmentCatalog(value.SimFlowEnabled())...)
			catalog = append(catalog, value.mcpBusinessTools()...)
		}
		result = map[string]any{"tools": catalog}
	case "tools/call":
		text := reply.Body
		if toolError {
			text = "Invalid tool arguments"
		} else if reply.Status == http.StatusOK {
			text = mcpToolResponse(reply.Body, target)
		}
		result = map[string]any{
			"content": []map[string]any{{"type": "text", "text": text}},
			"isError": toolError || reply.Status >= 400,
		}
	}
	writeRPC(writer, http.StatusOK, rpcResult{JSONRPC: "2.0", ID: requestID, Result: result})
}

func parseRPCID(raw json.RawMessage) (any, bool, bool) {
	if len(raw) == 0 {
		return nil, false, true
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, true, false
	}
	var text string
	if raw[0] == '"' {
		if err := json.Unmarshal(raw, &text); err != nil || text == "" || len(text) > 128 || !utf8.ValidString(text) {
			return nil, true, false
		}
		return text, true, true
	}
	numeric := string(raw)
	if strings.ContainsAny(numeric, ".eE") {
		return nil, true, false
	}
	parsed, err := strconv.ParseInt(numeric, 10, 64)
	if err != nil {
		return nil, true, false
	}
	return parsed, true, true
}

func validInitialize(raw json.RawMessage) bool {
	var params initializeParams
	if !decodeParams(raw, &params) {
		return false
	}
	return strings.TrimSpace(params.ProtocolVersion) != "" && len(params.ProtocolVersion) <= 64 && params.Capabilities != nil &&
		params.ClientInfo.Name != "" && params.ClientInfo.Version != "" &&
		len(params.ClientInfo.Name) <= 128 && len(params.ClientInfo.Version) <= 128
}

func decodeParams(raw json.RawMessage, destination any) bool {
	if len(raw) == 0 {
		raw = []byte("{}")
	}
	if trimmed := bytes.TrimSpace(raw); len(trimmed) == 0 || trimmed[0] != '{' {
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return false
	}
	var extra any
	return errors.Is(decoder.Decode(&extra), io.EOF)
}

func restoreArguments(target model.Target, args map[string]json.RawMessage) (*restore.Input, bool) {
	var ref string
	switch target {
	case restore.Points:
		return nil, len(args) == 0
	case restore.Preview:
		var count *int
		if len(args) != 2 || json.Unmarshal(args["snapshot_id"], &ref) != nil || !receiptPattern.MatchString(ref) ||
			json.Unmarshal(args["replay_segments"], &count) != nil || count == nil || *count < 0 || *count > 65535 {
			return nil, false
		}
		input := restore.PreviewInput(ref, *count)
		return &input, true
	case restore.Apply:
		if len(args) != 1 || json.Unmarshal(args["plan_id"], &ref) != nil || !receiptPattern.MatchString(ref) {
			return nil, false
		}
		input := restore.ApplyInput(ref)
		return &input, true
	}
	return nil, false
}

func singleReceipt(arguments map[string]json.RawMessage) (string, bool) {
	if len(arguments) != 1 {
		return "", false
	}
	raw, found := arguments["receipt"]
	if !found {
		return "", false
	}
	var value string
	err := json.Unmarshal(raw, &value)
	return value, err == nil
}

func (value *Runtime) issueMCPSession(peerRef string) (string, int64, error) {
	random := make([]byte, 24)
	if _, err := rand.Read(random); err != nil {
		return "", 0, err
	}
	expires := value.now().Add(MCPSessionSeconds * time.Second).Unix()
	base := strconv.FormatInt(expires, 10) + "." + hex.EncodeToString(random)
	signature := value.mcpSessionSignature(base, peerRef)
	return base + "." + signature, expires, nil
}

func (value *Runtime) validMCPSession(session, peerRef string) bool {
	if !sessionValuePattern.MatchString(session) {
		return false
	}
	position := strings.LastIndexByte(session, '.')
	base, signature := session[:position], session[position+1:]
	expiry, err := strconv.ParseInt(base[:10], 10, 64)
	if err != nil {
		return false
	}
	remaining := expiry - value.now().Unix()
	return remaining > 0 && remaining <= MCPSessionSeconds &&
		hmac.Equal([]byte(signature), []byte(value.mcpSessionSignature(base, peerRef))) &&
		value.mcpSessions.active(value.mcpSessionKey(session), expiry)
}

func (value *Runtime) mcpSessionSignature(base, peerRef string) string {
	return privacy.Digest(value.Config.PrivacyKey,
		"mcp-session-v1:"+value.Config.SensorID+":"+peerRef+":"+base, 64)
}

func writeRPCError(writer http.ResponseWriter, id any, code int, message string, status int) {
	writeRPC(writer, status, rpcError(id, code, message))
}

func rpcError(id any, code int, message string) rpcResult {
	return rpcResult{JSONRPC: "2.0", ID: id, Error: &rpcFailure{Code: code, Message: message}}
}

func writeRPC(writer http.ResponseWriter, status int, value rpcResult) {
	writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	writer.Header().Set("Cache-Control", "no-store")
	writer.Header().Set("X-Content-Type-Options", "nosniff")
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(value)
}

func toolCatalog(includeRestore bool) []map[string]any {
	return toolCatalogWithChain(includeRestore, false)
}

func toolCatalogWithChain(includeRestore, includeChain bool) []map[string]any {
	names := make([]string, 0, len(tools))
	for name, spec := range tools {
		if (!includeChain && spec.target == job.Receipt) || (!includeRestore && restore.IsTarget(string(spec.target))) {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	result := make([]map[string]any, 0, len(names))
	for _, name := range names {
		properties := map[string]any{}
		required := []string{}
		reference := map[string]any{"type": "string", "pattern": receiptPattern.String()}
		switch name {
		case "read_review_receipt":
			properties["reference"] = reference
			required = append(required, "reference")
		case "diagnostic_receipt":
			properties["receipt"] = reference
			required = append(required, "receipt")
		case "preview_restore":
			properties["snapshot_id"] = reference
			properties["replay_segments"] = map[string]any{"type": "integer", "minimum": 0, "maximum": 65535}
			required = append(required, "snapshot_id", "replay_segments")
		case "apply_restore":
			properties["plan_id"] = reference
			required = append(required, "plan_id")
		}
		result = append(result, map[string]any{
			"name": name, "description": tools[name].description,
			"inputSchema": map[string]any{"type": "object", "properties": properties,
				"required": required, "additionalProperties": false},
			"annotations": map[string]any{"readOnlyHint": name != "apply_restore", "openWorldHint": false},
		})
	}
	return result
}

func mcpToolResponse(body string, target model.Target) string {
	var document map[string]any
	decoder := json.NewDecoder(strings.NewReader(body))
	decoder.UseNumber()
	if decoder.Decode(&document) != nil {
		return body
	}
	changed := false
	maintenance, _ := document["maintenance"].(map[string]any)
	completed := maintenance["stage"] == "receipt_recorded"
	if _, hasNext := maintenance["next"]; hasNext {
		nextTool := ""
		switch maintenance["stage"] {
		case "catalog_available":
			nextTool = "list_projects"
		case "catalog_requested", "catalog_reviewed": // Retained event replies can use the old stage names.
			nextTool = "read_app_config"
		case "configuration_requested", "configuration_reviewed", "awaiting_receipt":
			nextTool = "service_diagnostics"
		}
		if nextTool != "" {
			maintenance["next_tool"] = nextTool
		}
		// HTTP and MCP use separate sessions; a web link cannot continue this workflow.
		delete(maintenance, "next")
		changed = true
	}
	if target == "debug" {
		if completed {
			document["receipt_tool"] = "diagnostic_receipt"
			delete(document, "diagnostic_check")
			delete(document, "receipt")
			delete(document, "instruction")
			changed = true
		} else if raw, ok := document["diagnostic_check"].(string); ok {
			receipt := raw[strings.LastIndex(raw, "/")+1:]
			if receiptPattern.MatchString(receipt) {
				delete(document, "diagnostic_check")
				document["receipt_tool"] = "diagnostic_receipt"
				document["receipt"] = receipt
				document["instruction"] = "Call diagnostic_receipt with receipt on this service."
				changed = true
			}
		}
	}
	if !changed {
		return body
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		return body
	}
	return string(encoded)
}

func appendUnique(values []model.Signal, extra model.Signal) []model.Signal {
	for _, value := range values {
		if value == extra {
			return values
		}
	}
	values = append(values, extra)
	sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
	return values
}

func safeMethod(value string) string {
	switch value {
	case "initialize", "ping", "tools/list", "tools/call", "notifications/initialized", "notifications/cancelled", "server/discover", "subscriptions/listen",
		"resources/list", "resources/templates/list", "resources/read", "resources/subscribe", "resources/unsubscribe", "prompts/list", "prompts/get":
		return value
	}
	return "[other]"
}

func printableName(value string) string {
	if value == "" {
		return "[unknown]"
	}
	for _, r := range value {
		if r < 0x20 || r > 0x7e || r == ' ' {
			return "[unknown]"
		}
	}
	if len(value) > 64 {
		return "[unknown]"
	}
	return value
}
