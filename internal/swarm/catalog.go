// Package swarm describes declarative enterprise HTTP simulations.
// Plans carry catalog IDs only. No executable content, URLs or files are accepted.
package swarm

import (
	"encoding/hex"
	"slices"
	"sync"

	"github.com/Coff0xc/sahara/internal/bizsim"
)

const (
	LegacyServices = 24 // No explicit budget in the v1 heartbeat.
	MaxServices    = 64
)

type Service struct {
	ID    string `json:"id"`
	Group string `json:"group"`
	ZH    string `json:"zh"`
	EN    string `json:"en"`
	Path  string `json:"path"`
	Body  string `json:"-"`
}

// Catalog is extended during package initialization. Treat it as read-only
// afterwards, like the localized snapshots built from the same services.
var Catalog = []Service{
	{"directory", "identity", "企业目录", "Company directory", "/directory/v1/units", `{"units":[{"id":"e12","name":"Platform","seats":38},{"id":"e20","name":"Finance","seats":16}],"revision":8}`},
	{"sso", "identity", "单点登录元数据", "SSO metadata", "/.well-known/openid-configuration", `{"issuer":"https://identity.example.invalid","scopes_supported":["openid","profile"],"response_types_supported":["code"],"subject_types_supported":["public"]}`},
	{"iam", "identity", "权限治理", "Access governance", "/iam/v1/reviews", `{"reviews":[{"id":"AC-426","resource":"Reports","status":"pending","team":"Finance"}]}`},
	{"vpn", "identity", "远程接入网关", "VPN gateway status", "/remote/status.json", `{"service":"Remote Access","regions":[{"id":"office-west","connections":32,"available":true}],"maintenance":false}`},
	{"mail", "office", "企业邮箱", "Mail service", "/mail/api/folders", `{"folders":[{"name":"Inbox","unread":7},{"name":"Archive","unread":0}],"quota_mb":4096}`},
	{"drive", "office", "企业网盘", "Team drive", "/drive/v1/shared", `{"volumes":[{"name":"Operations","entries":14},{"name":"Product","entries":23}],"sync":"complete"}`},
	{"oa", "office", "OA 审批", "Office approvals", "/oa/api/requests", `{"items":[{"id":"OA-1418","title":"Travel budget","state":"review"},{"id":"OA-1431","title":"Quarterly order","state":"approved"}]}`},
	{"wiki", "office", "知识库", "Knowledge base", "/wiki/rest/api/space", `{"results":[{"id":8,"key":"OPS","name":"Operations"},{"id":10,"key":"PM","name":"Project Management"}],"size":2}`},
	{"erp", "business", "ERP 采购", "ERP purchasing", "/erp/api/purchase-orders", `{"orders":[{"number":"PO-0412","quantity":48,"currency":"CNY","approval":"pending","warehouse":"WH-3"}]}`},
	{"crm", "business", "CRM 客户管理", "CRM accounts", "/crm/api/accounts", `{"total":2,"accounts":[{"id":"A-26","name":"Dune Labs","stage":"pilot"},{"id":"A-34","name":"Ochre Systems","stage":"evaluation"}]}`},
	{"hr", "business", "人力资源", "HR operations", "/hr/api/positions", `{"open":[{"code":"IT-18","team":"IT","headcount":3}],"review_cycle":"Q4"}`},
	{"finance", "business", "财务报销", "Finance", "/finance/v1/ledger", `{"period":"Q2","currency":"CNY","items":[{"ref":"FI-129","cost_center":"IT","budget":5000,"approved":3100}]}`},
	{"mes", "business", "MES 生产线", "MES production", "/mes/v1/lines", `{"lines":[{"id":"L02","batch":"B-1149","state":"running","units":145},{"id":"L07","state":"inspection","units":0}]}`},
	{"wms", "business", "WMS 仓储", "Warehouse", "/wms/v1/inventory", `{"warehouse":"WH-3","items":[{"sku":"A-12","stock":129,"allocated":48}]}`},
	{"itsm", "platform", "IT 服务台", "IT service desk", "/servicedesk/api/tickets", `{"tickets":[{"key":"OPS-314","priority":"P2","summary":"Backup window review","state":"open"}]}`},
	{"git", "platform", "代码仓库", "Git projects", "/api/v4/projects", `[{"id":14,"name":"reporting","path_with_namespace":"finance/reporting","default_branch":"main","visibility":"internal"}]`},
	{"ci", "platform", "持续集成", "CI builds", "/ci/api/json", `{"jobs":[{"name":"reporting-main","color":"blue"},{"name":"warehouse-stage","color":"yellow"}],"quietingDown":false}`},
	{"registry", "platform", "镜像仓库", "Image registry", "/v2/_catalog", `{"repositories":["finance/reporting","warehouse/service","infra/monitor"]}`},
	{"k8s", "platform", "容器集群", "Kubernetes inventory", "/api/v1/namespaces", `{"kind":"NamespaceList","apiVersion":"v1","items":[{"metadata":{"name":"reporting"},"status":{"phase":"Active"}},{"metadata":{"name":"ops"},"status":{"phase":"Active"}}]}`},
	{"grafana", "data", "监控面板", "Dashboard health", "/api/health", `{"database":"ok","version":"10.4.1","commit":"release"}`},
	{"metrics", "data", "指标平台", "Metrics targets", "/api/v1/targets", `{"status":"success","data":{"activeTargets":[{"labels":{"job":"inventory"},"health":"up","lastError":""}],"droppedTargets":[]}}`},
	{"search", "data", "搜索集群", "Search cluster", "/_cluster/health", `{"cluster_name":"ops-search","status":"green","number_of_nodes":3,"active_shards":12,"unassigned_shards":0}`},
	{"backup", "data", "备份中心", "Backup console", "/backup/api/jobs", `{"jobs":[{"id":"BK-02","name":"Warehouse","retention_days":30,"status":"completed","size_mb":1278}]}`},
	{"object", "data", "对象存储", "Object storage", "/storage/v1/buckets", `{"items":[{"name":"ops-archive","versioning":true},{"name":"team-reports","versioning":false}]}`},
	{"ai", "data", "模型目录", "AI model catalog", "/models/v1/catalog", `{"models":[{"id":"sahara-report","state":"ready","context":8192},{"id":"sahara-inventory","state":"offline"}]}`},
}

func Lookup(id string) (Service, bool) {
	for _, it := range Catalog {
		if it.ID == id {
			return it, true
		}
	}
	return Service{}, false
}

func Valid(ids []string) bool {
	if len(ids) > MaxServices {
		return false
	}
	for i, id := range ids {
		if _, ok := Lookup(id); !ok || slices.Contains(ids[:i], id) {
			return false
		}
	}
	return true
}

// The control plane only sends a node its own assignment.
type Program struct {
	Scene              *SceneUpdate `json:"scene,omitempty"`
	ReadResultsVersion int          `json:"read_results_version,omitempty"`
	RequireArtifact    bool         `json:"require_artifact,omitempty"`
	RequirePurchase    bool         `json:"require_purchase,omitempty"`
	CheckVersion       int          `json:"check_version,omitempty"`
	Language           string       `json:"language"`
	Revision           int          `json:"revision"`
	Generation         int          `json:"generation"`
	Services           []string     `json:"services"`
}
type Report struct {
	Scene            *SceneReceipt    `json:"scene,omitempty"`
	ReadResults      *ReadResults     `json:"read_results,omitempty"`
	Artifact         *ArtifactCheck   `json:"artifact,omitempty"`
	Checks           int64            `json:"checks,omitempty"`
	Failures         []string         `json:"failed_checks,omitempty"`
	Purchase         string           `json:"purchase,omitempty"`
	PurchaseRevision int              `json:"purchase_revision,omitempty"`
	PurchaseDigest   string           `json:"purchase_digest,omitempty"`
	Language         string           `json:"language"`
	Revision         int              `json:"revision"`
	Generation       int              `json:"generation"`
	Counts           map[string]int64 `json:"counts"`
}

func (r Report) Valid() bool {
	if r.Scene != nil && !r.Scene.valid() {
		return false
	}
	if r.ReadResults != nil && !r.ReadResults.valid(r) {
		return false
	}
	if a := r.Artifact; a != nil {
		if r.Checks == 0 || a.Revision < 1 || len(a.Bundle) != 64 || len(a.Digest) != 64 || r.Purchase != "" {
			return false
		}
		if _, err := hex.DecodeString(a.Bundle + a.Digest); err != nil {
			return false
		}
	}
	if r.Revision < 0 || r.Generation < 1 || len(r.Counts) > MaxServices || r.Checks < 0 || len(r.Failures) > len(r.Counts) || r.Checks == 0 && (len(r.Failures) > 0 || r.Purchase != "") {
		return false
	}
	if r.Purchase != "" {
		if len(r.Purchase) != 64 {
			return false
		}
		if _, err := hex.DecodeString(r.Purchase); err != nil {
			return false
		}
	}
	if r.PurchaseRevision != 0 || r.PurchaseDigest != "" {
		if r.Purchase == "" || r.PurchaseRevision < 1 || len(r.PurchaseDigest) != 64 {
			return false
		}
		if _, err := hex.DecodeString(r.PurchaseDigest); err != nil {
			return false
		}
	}
	for i, id := range r.Failures {
		if _, ok := r.Counts[id]; !ok || slices.Contains(r.Failures[:i], id) {
			return false
		}
	}
	for id, n := range r.Counts {
		if _, ok := Lookup(id); !ok || n < 0 {
			return false
		}
	}
	return true
}

func ValidLanguage(lang string) bool {
	switch lang {
	case "", "auto", "zh", "en", "ja", "es", "fr", "de":
		return true
	}
	return false
}

func IsPurchaseService(id string) bool {
	switch id {
	case "erp", "finance", "oa", "wms", "supply-receipts":
		return true
	}
	return false
}

type ArtifactCheck struct {
	Bundle   string `json:"bundle"`
	Revision int    `json:"revision"`
	Digest   string `json:"digest"`
}

func IsArtifactService(id string) bool {
	return id == "git" || id == "ci" || id == "registry"
}

// Capability describes the catalog contract. Runtime checks are reported by
// the individual node and never inferred from this declaration.
type Capability struct {
	Service
	Mode             string `json:"mode"`
	Template         string `json:"template,omitempty"`
	BusinessResource string `json:"business_resource,omitempty"`
	SceneGroup       string `json:"scene_group,omitempty"`
}

// Build lazily so resources.go has appended every industry before the first
// external call. Only static declarations belong here, never node grants.
var catalogCapabilities = sync.OnceValue(buildCapabilities)

// Capabilities returns a caller-owned slice. Capability and its embedded
// Service contain only strings, so a shallow copy isolates all fields.
func Capabilities() []Capability {
	return slices.Clone(catalogCapabilities())
}

func buildCapabilities() []Capability {
	items := make([]Capability, len(Catalog))
	for i, service := range Catalog {
		entry := Capability{Service: service, Mode: "snapshot", SceneGroup: SceneGroup(service)}
		if bizsim.Registered(service.ID) {
			entry.BusinessResource = bizsim.Canonical(service.ID)
		}
		switch {
		case IsPurchaseService(service.ID):
			entry.Mode, entry.Template = "workflow_capable", "purchase-review"
		case IsArtifactService(service.ID):
			entry.Mode, entry.Template = "workflow_capable", "artifact-search"
		}
		items[i] = entry
	}
	return items
}
