package control

import (
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
)

func TestWorkflowReadinessIsProtocolAndNodeScoped(t *testing.T) {
	now := time.Now()
	server := &Server{workflows: map[string]workflowSample{
		"test-http": {model.WorkflowCapabilities{Version: Version, Listening: true, Chain: true, Workflow: true}, now},
		"other-ssh": {model.WorkflowCapabilities{Version: Version, Listening: true, Chain: true, Workflow: true}, now},
	}}
	if !server.workflowHealth("test", "http", now).Ready || server.workflowHealth("test", "ssh", now).Reported ||
		server.workflowHealth("test", "mcp", now).Ready {
		t.Fatal("missing, disabled, or foreign protocol was treated as ready")
	}
	if server.workflowHandoffFailure("test", "mcp") != "capability_missing" ||
		server.workflowHandoffFailure("test", "ssh") != "service_unavailable" {
		t.Fatal("disabled capability and missing service were conflated")
	}
	ssh := server.workflows["other-ssh"]
	server.workflows["test-ssh"] = ssh
	http := server.workflows["test-http"]
	http.MCP = true
	server.workflows["test-http"] = http
	for _, protocol := range []string{"http", "ssh", "mcp"} {
		if service := server.workflowHealth("test", protocol, now); !service.Ready {
			t.Fatalf("%s not ready after report: %+v", protocol, service)
		}
		if service := server.workflowHealth("test", protocol, now.Add(workflowFreshFor)); service.Ready || !service.Reported {
			t.Fatalf("%s expiry lost distinction from missing report: %+v", protocol, service)
		}
	}
}
