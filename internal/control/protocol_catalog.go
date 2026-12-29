package control

import (
	"context"
	"strings"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/swarm"
)

// ProtocolCatalog describes the installed server implementation. A catalog
// entry is a support boundary, while a heartbeat is a process observation.
// The two versions evolve independently, including for older node releases.
type protocolCatalog struct {
	Version     int                      `json:"version"`
	Release     string                   `json:"release"`
	Services    []protocolCapability     `json:"services"`
	Depth       map[string]protocolDepth `json:"depth"`
	Wire        int                      `json:"wire_protocols"`
	Projections int                      `json:"http_projections"`
	Resources   int                      `json:"catalog_routes"`
	Workflows   int                      `json:"business_templates"`
}

type protocolDepth struct {
	Listener    string         `json:"listener"`
	Persistence string         `json:"persistence"`
	Evidence    string         `json:"evidence"`
	Last        *protocolCheck `json:"last,omitempty"`
}
type protocolCheck struct {
	Release string `json:"release"`
	Client  string `json:"client"`
	Outcome string `json:"outcome"`
	Reason  string `json:"reason,omitempty"`
	At      int64  `json:"at"`
}

func (s *Server) protocolChecks(ctx context.Context, catalog *protocolCatalog) {
	items, err := s.validationRecords(ctx, true, "")
	if err != nil {
		return
	}
	for _, item := range items {
		d := catalog.Depth[item.Protocol]
		d.Last = &protocolCheck{item.Release, item.Client, item.Outcome, item.Reason, item.At}
		catalog.Depth[item.Protocol] = d
	}
}

type protocolCapability struct {
	Protocol    string   `json:"protocol"`
	Versions    []string `json:"versions"`
	Config      []string `json:"config"`
	Operations  []string `json:"operations"`
	Clients     []string `json:"client_regressions"`
	Boundary    string   `json:"boundary"`
	Observation string   `json:"observation"`
	Source      string   `json:"state_source"`
}

func currentProtocolCatalog() protocolCatalog {
	catalog := protocolCatalog{Version: 1, Release: Version, Services: []protocolCapability{
		{"http", []string{"HTTP/1.1", "HTTPS (optional)"}, []string{"TRAP_HTTP_PORT"},
			[]string{"synthetic portal", "public asset GET/HEAD", "ETag", "single range"},
			[]string{"Go net/http: TestHTTPPublicAssetsETagAndSingleRanges", "Go net/http: TestDeviceHandoffLoopbackClients"},
			"Synthetic routes; single range only", "Listener traffic and application observations", "listener:http"},
		{"ssh", []string{"SSH-2"}, []string{"TRAP_SSH_PORT"},
			[]string{"virtual filesystem", "exec", "PTY", "read-only workflows"},
			[]string{"Go x/crypto/ssh: TestSSHPTYRealClientInput", "Paramiko (optional): TestSSHParamikoLoopback"},
			"Virtual commands and bounded terminal modes", "Listener traffic and terminal lifecycle", "listener:ssh"},
		{"mcp", []string{"2025-11-25", "2026-07-28"}, []string{"TRAP_HTTP_PORT", "TRAP_MCP_ENABLED"},
			[]string{"resource discovery and reads", "prompts", "subscriptions", "synthetic tools (session endpoint)"},
			[]string{"MCP SDK: TestMCPResourceFeedSDK", "MCP SDK: TestMCPReadOnlySDK"},
			"Read-only endpoint has no tools; shared HTTP listener", "RPC, sessions, feeds and admission counters", "protocol:mcp"},
		{"redis", []string{"RESP2", "RESP3"}, []string{"TRAP_REDIS_PORT"},
			[]string{"database 0", "fixed synthetic keys", "bounded collection reads"},
			[]string{"go-redis/v9 v9.11.0 (optional): TestLowInteractionClients", "TestRedisCatalogConnection"},
			"Fixed synthetic snapshot; no write operations", "Process connection and command counters", "protocol:redis"},
		{"mysql", []string{"MySQL protocol 4.1"}, []string{"TRAP_MYSQL_PORT"},
			[]string{"demo database", "synthetic table metadata", "fixed read-only queries"},
			[]string{"go-sql-driver/mysql v1.10.0 (optional): TestLowInteractionClients", "TestMySQLCatalogConnection"},
			"Fixed query subset; no arbitrary SQL, prepared statements or writes", "Process connection and command counters", "protocol:mysql"},
		{"ftp", []string{"FTP control channel"}, []string{"TRAP_FTP_PORT"},
			[]string{"virtual directory navigation", "current path", "control session parameters, status and reset"},
			[]string{"Python ftplib (optional): TestLowInteractionClients", "TestFTPAnonymousVirtualDirectory", "TestFTPControlParametersAndStatus", "TestFTPSessionReinitialize"},
			"No data channel or filesystem transfer", "Process connection and command counters", "protocol:ftp"},
		{"smtp", []string{"SMTP", "STARTTLS (optional)"}, []string{"TRAP_SMTP_PORT", "TRAP_SMTP_STARTTLS_ENABLED"},
			[]string{"greeting", "capabilities", "reset", "quit"},
			[]string{"Python smtplib (optional): TestLowInteractionClients", "Go net/smtp: TestSMTPStartTLSClient"},
			"Control dialogue only; no mail delivery; TLS counters local", "Process connection and command counters", "protocol:smtp"},
		{"telnet", []string{"Telnet", "status template v1/v2"}, []string{"TRAP_TELNET_PORT", "TRAP_STATUS_TEMPLATE_FILE"},
			[]string{"negotiation", "synthetic catalog, status and navigation"},
			[]string{"Python telnetlib (optional): TestTelnetRealClients", "TestStatusV2RealClients"},
			"Bounded status dialogue", "Process command and navigation counters", "protocol:telnet"},
		{"status", []string{"status template v1/v2"}, []string{"TRAP_STATUS_PORT", "TRAP_STATUS_TEMPLATE_FILE"},
			[]string{"synthetic catalog, status and navigation"},
			[]string{"TestStatusV2RealClients"},
			"Bounded declarative status dialogue", "Process command and navigation counters", "protocol:status"},
		{"file-model", []string{"HTTP catalog v1"}, []string{"TRAP_HTTP_PORT", "/_sensor/models/files/catalog.json"},
			[]string{"synthetic catalog", "file metadata", "fixed text GET/HEAD", "ETag and single range"},
			[]string{"Go net/http: TestNormalModelsLoopback"},
			"Loopback-only fixed resources; no filesystem, upload or transfer protocol", "Managed loopback reads and rejections", "model:file-model"},
		{"cloud-model", []string{"HTTP inventory v1"}, []string{"TRAP_HTTP_PORT", "/_sensor/models/cloud/inventory.json"},
			[]string{"synthetic namespace inventory", "desired and ready instance counts", "GET/HEAD and ETag"},
			[]string{"Go net/http: TestNormalModelsLoopback"},
			"Loopback-only fixed data; no cloud provider operations", "Managed loopback reads and rejections", "model:cloud-model"},
		{"docker-model", []string{"HTTP Docker list projection v1.45"}, []string{"TRAP_HTTP_PORT", "/_sensor/models/docker/v1.45/containers/json"},
			[]string{"container names, image labels and state"}, []string{"Go net/http: TestNormalModelsLoopback", "TestLocalResourceContracts"},
			"Loopback only. No daemon access or lifecycle operations", "Managed loopback reads and rejections", "model:docker-model"},
		{"kubernetes-model", []string{"HTTP apps/v1 projection"}, []string{"TRAP_HTTP_PORT", "/_sensor/models/kubernetes/apis/apps/v1/namespaces/training/deployments"},
			[]string{"training namespace deployment replicas"}, []string{"Go net/http: TestNormalModelsLoopback", "TestLocalResourceContracts"},
			"Loopback only. No cluster access, watch or mutations", "Managed loopback reads and rejections", "model:kubernetes-model"},
		{"share-model", []string{"HTTP share catalog v1"}, []string{"TRAP_HTTP_PORT", "/_sensor/models/shares/catalog.json"},
			[]string{"list shares and read the linked synthetic guide"}, []string{"Go net/http: TestNormalModelsLoopback", "TestLocalResourceContracts"},
			"Loopback only. No SMB wire service or filesystem access", "Managed loopback reads and rejections", "model:share-model"},
		{"desktop-model", []string{"HTTP desktop catalog v1"}, []string{"TRAP_HTTP_PORT", "/_sensor/models/desktops/catalog.json"},
			[]string{"view display and application inventory"}, []string{"Go net/http: TestNormalModelsLoopback", "TestLocalResourceContracts"},
			"Loopback only. No RDP wire service or remote session", "Managed loopback reads and rejections", "model:desktop-model"},
		{"dns", []string{"DNS IPv4 UDP"}, []string{"TRAP_LOCAL_DNS_PORT", "serve local-dns --port 15353"},
			[]string{"inventory.sahara.test. A", "fixed TTL", "negative answer for missing name"},
			[]string{"Go net.Resolver: TestDNSNormalResolver"},
			"Loopback-only fixed synthetic record; no recursive resolution, forwarding or TCP listener", "Managed datagram answers and rejections; standalone unreported", "model:dns"},
		{"postgresql", []string{"PostgreSQL protocol 3.0 simple query"}, []string{"TRAP_LOCAL_POSTGRES_PORT", "serve local-postgres --port 15432"},
			[]string{"fixed demo catalog", "text result set", "normal query rejection"},
			[]string{"lib/pq v1.12.3 (optional): TestPostgresNormalClient"},
			"Loopback-only fixed user and catalog; no passwords, TLS, prepared statements, arbitrary SQL or real database", "Managed query completions and rejections; standalone unreported", "model:postgresql"},
		{"modbus", []string{"Modbus/TCP"}, []string{"serve local-modbus --port 1502"},
			[]string{"unit 1", "read input registers 0 to 3 (FC04)"},
			[]string{"Go TCP: TestModbusLocalRead"},
			"Loopback-only synthetic registers, no writes or field device access", "Standalone local process, no heartbeat", "standalone:modbus"},
		{"mqtt", []string{"MQTT 3.1.1"}, []string{"serve local-mqtt --port 11883"},
			[]string{"clean session", "subscribe to demo/plant/line1/telemetry", "one QoS 0 snapshot", "ping"},
			[]string{"Go TCP: TestMQTTLocalSubscription"},
			"Loopback-only synthetic telemetry, no client publishing, credentials or forwarding", "Standalone local process, no heartbeat", "standalone:mqtt"},
	}}
	catalog.Depth = make(map[string]protocolDepth)
	catalog.Resources, catalog.Workflows = len(swarm.Catalog), len(job.Domains())
	for _, p := range catalog.Services {
		d := protocolDepth{Listener: "dedicated", Persistence: "connection", Evidence: "counters"}
		switch p.Protocol {
		case "http", "ssh", "mcp":
			d.Persistence, d.Evidence = "workflow", "case"
			if p.Protocol == "mcp" {
				d.Listener = "shared_http"
			}
		case "redis", "smtp", "ftp", "mysql":
			d.Evidence = "login"
		case "dns", "postgresql", "mqtt", "modbus":
			d.Listener, d.Persistence = "loopback", "fixed"
			if strings.HasPrefix(p.Source, "standalone:") {
				d.Evidence = "standalone"
			}
		}
		if strings.HasSuffix(p.Protocol, "-model") {
			d.Listener, d.Persistence = "local_projection", "fixed"
			catalog.Projections++
		} else {
			catalog.Wire++
		}
		catalog.Depth[p.Protocol] = d
	}
	return catalog
}
