package sensor

import (
	"encoding/json"
	"fmt"
	"time"
)

const (
	mcpReleaseURI        = "ops://staging/release"
	mcpReviewURI         = "ops://staging/review"
	mcpBuildPrefix       = "ops://staging/builds/"
	mcpReviewPrompt      = "review_release"
	mcpReviewDescription = "Prepare a read-only review of the current staging build."
)

type readResourceParams struct {
	mcpMeta
	URI string `json:"uri"`
}

type getPromptParams struct {
	mcpMeta
	Name      string `json:"name"`
	Arguments struct {
		Build string          `json:"build"`
		Focus json.RawMessage `json:"focus"`
	} `json:"arguments"`
}

// All collections are single-page. No opaque continuation token is issued.
func validListParams(raw json.RawMessage) bool {
	var params listParams
	return decodeParams(raw, &params) && (len(params.Cursor) == 0 || string(params.Cursor) == `""`)
}

// mcpCatalog produces only local, synthetic data. The second return value
// is a known catalog name suitable for the encrypted evidence summary.
// Neither a caller-provided URI nor a prompt argument is ever dereferenced.
func (value *Runtime) mcpCatalog(method string, raw json.RawMessage) (map[string]any, string, int, string) {
	switch method {
	case "resources/list", "resources/templates/list", "prompts/list":
		if !validListParams(raw) {
			return nil, "", -32602, "Invalid list parameters"
		}
	}
	switch method {
	case "resources/list":
		return map[string]any{"resources": []map[string]string{
			{"uri": mcpReleaseURI, "name": "current_release", "description": "Current staging release and build record.", "mimeType": "application/json"},
			{"uri": mcpReviewURI, "name": "review_checklist", "description": "Staging release review checklist.", "mimeType": "text/plain"},
		}}, "", 0, ""
	case "resources/templates/list":
		return map[string]any{"resourceTemplates": []map[string]string{
			{"uriTemplate": mcpBuildPrefix + "{build}", "name": "build_record", "description": "Build record for the current staging release.", "mimeType": "application/json"},
		}}, "", 0, ""
	case "resources/read":
		var params readResourceParams
		if !decodeParams(raw, &params) || params.URI == "" {
			return nil, "", -32602, "Invalid resource parameters"
		}
		content, name := value.mcpResource(params.URI)
		if content == nil {
			return nil, "", -32002, "Resource not found"
		}
		return map[string]any{"contents": []map[string]string{content}}, name, 0, ""
	case "prompts/list":
		return map[string]any{"prompts": []map[string]any{{
			"name": mcpReviewPrompt, "description": mcpReviewDescription,
			"arguments": []map[string]any{
				{"name": "build", "description": "Current build from " + mcpReleaseURI, "required": true},
				{"name": "focus", "description": "compatibility or verification (default)", "required": false},
			},
		}}}, "", 0, ""
	case "prompts/get":
		var params getPromptParams
		if !decodeParams(raw, &params) || params.Name != mcpReviewPrompt {
			return nil, "", -32602, "Invalid prompt"
		}
		focus := "verification"
		if supplied := params.Arguments.Focus; len(supplied) > 0 {
			if string(supplied) == "null" || json.Unmarshal(supplied, &focus) != nil || (focus != "compatibility" && focus != "verification") {
				return nil, mcpReviewPrompt, -32602, "Invalid prompt arguments"
			}
		}
		if params.Arguments.Build == "" || params.Arguments.Build != value.Persona.Build {
			return nil, mcpReviewPrompt, -32602, "Invalid prompt arguments"
		}
		record, _ := value.mcpResource(mcpBuildPrefix + value.Persona.Build)
		return map[string]any{
			"description": mcpReviewDescription,
			"messages": []map[string]any{
				{"role": "user", "content": map[string]any{"type": "resource", "resource": record}},
				{"role": "user", "content": map[string]string{"type": "text", "text": "Summarize the staging release with a focus on " + focus + ". Identify missing information. Do not make any changes."}},
			},
		}, mcpReviewPrompt, 0, ""
	}
	return nil, "", -32601, "Method not found"
}

func (value *Runtime) mcpResource(uri string) (map[string]string, string) {
	service, build := value.Persona.Service, value.Persona.Build
	buildURI := mcpBuildPrefix + build
	name := ""
	data := map[string]string{"service": service, "build": build, "environment": "staging"}
	switch uri {
	case mcpReleaseURI:
		name = "current_release"
		data["record"] = buildURI
		data["checklist"] = mcpReviewURI
		// This is the synthetic review schedule, not a deployment timestamp.
		data["review_window_utc"] = value.now().UTC().Truncate(time.Minute).Format(time.RFC3339)
	case mcpReviewURI:
		return map[string]string{"uri": mcpReviewURI, "mimeType": "text/plain", "text": fmt.Sprintf("Review %s build %s in staging. Confirm the build identifier, document compatibility checks and record any missing verification. Changes require operator approval.", service, build)}, "review_checklist"
	case buildURI:
		name = "build_record"
		data["access"] = "read-only"
		data["change_policy"] = "operator approval required"
	default:
		return nil, ""
	}
	encoded, _ := json.Marshal(data)
	return map[string]string{"uri": uri, "mimeType": "application/json", "text": string(encoded)}, name
}
