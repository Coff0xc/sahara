package model

// WorkflowCapabilities are self-reported by an authenticated protocol listener.
type WorkflowCapabilities struct {
	Version   string `json:"version"`
	Listening bool   `json:"listening"`
	Workflow  bool   `json:"workflow"`
	Chain     bool   `json:"chain"`
	MCP       bool   `json:"mcp"`
}
