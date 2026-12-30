package config

import (
	"bufio"
	"errors"
	"fmt"
	"math"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/fernet"
	"github.com/Coff0xc/sahara/internal/narrative"
)

var (
	sensorPattern = regexp.MustCompile(`^[a-z0-9-]{1,40}$`)
	nodePattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	seedPattern   = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

type Config struct {
	SimFlowEnabled         bool
	SimFlowDir             string
	SimFlowPostgresFile    string
	SimFlowSite            string
	SimFlowGeneration      string
	WorldRuntimeRoot       string
	EnterpriseSite         string
	EnterprisePolicyFile   string
	EnterpriseOverviewDir  string
	RegionalReviewConfig   string
	RegionalActivityConfig string
	EnterpriseZones        string
	StateDir               string
	RecoveryReplica        string
	ApproverToken          string
	WebhookAllowedCIDRs    string
	AdminToken             string
	SensorToken            string
	PrivacyKey             string
	// CorrelationKey links one planted credential across nodes and protocols.
	// It must be identical on every node; PrivacyKey is per-node and must not
	// silently stand in for it on multi-node deployments.
	CorrelationKey          string
	AuditKey                string
	CaseSigningKeyFile      string
	SensorID                string
	NodeID                  string
	PersonaSeed             string
	EvidenceKey             string
	AllowLegacy             bool
	RequireEvidenceApproval bool
	OperatorOIDCFile        string
	RequireOperatorOIDC     bool
	// Removing the option must not silently unlock a previously enforced center.
	RequireOperatorOIDCSet bool
	MaxNodes               int
	SwarmSlots             int
	ControlURL             string
	ControlCA              string
	// ControlPinnedCA is set only by the authenticated fleet device loader.
	// It deliberately has no environment variable or JSON representation.
	ControlPinnedCA              []byte `json:"-"`
	ControlAllowHTTP             bool
	ControlTLSCert               string
	ControlTLSKey                string
	SensorTLSCert                string
	SensorTLSKey                 string
	SensorTLSCA                  string
	TrialPort                    int
	TrialTLSCert                 string
	TrialTLSKey                  string
	TrialAllowHTTP               bool
	RetentionDays                int
	IngressAdmissionSLOBPS       int
	IngressHandlerSLOBPS         int
	EvidenceAdmissionDays        int
	RetentionArchiveRequired     bool
	PilotCounters                bool
	GeoIPCountryDB               string
	GeoIPASNDB                   string
	GeoIPCountrySHA256           string
	GeoIPASNSHA256               string
	SourceIndicatorsFile         string
	SourceIndicatorsSHA256       string
	MaxEvents                    int
	SSHLifecycleMaxEvents        int
	SSHLifecycleMaxEventsPerNode int
	SpoolLimit                   int
	RequestsPerMinute            int
	NotificationPerMinute        int
	NotificationMailFile         string
	NotificationHandoffFile      string
	MCPEnabled                   bool
	MCPRestoreEnabled            bool
	HTTPJobEnabled               bool
	SSHJobEnabled                bool
	WorkflowChainEnabled         bool
	WorkflowSSHAddress           string
	WorkflowMCPURL               string
	ScenarioBundle               string
	ScenarioRole                 string
	NarrativeProfile             string
	SSHConnections               int
	SSHIdleSeconds               int
	SSHSessionSeconds            int
	SSHRecording                 bool
	SSHRequirePlanted            bool
	SSHLifecycle                 bool
	SSHPort                      int
	HTTPPort                     int
	AgentPort                    int
	AgentTrustedPeer             string
	RedisPort                    int
	FTPPort                      int
	MySQLPort                    int
	SMTPPort                     int
	SMTPStartTLS                 bool
	TelnetPort                   int
	StatusPort                   int
	LocalDNSPort                 int
	LocalPostgresPort            int
	StatusTemplateFile           string
	PublicAILatencyMS            int
	PublicAIOllama               bool
	AgentEnabled                 bool
	ReviewURL                    string `json:"-"`
	ReviewModel                  string `json:"-"`
	ReviewAlias                  string
	ReviewKey                    string `json:"-"`
	ReviewTimeout                time.Duration
	LLMURL                       string
	LLMModel                     string
	LLMKey                       string
	LLMAllowHTTP                 bool
	LLMDailyCalls                int
	LLMSessionCalls              int
	LLMTimeout                   time.Duration
	MinimumDiskMB                int

	// TrustedProxyCIDRs identifies HTTP reverse proxies permitted to supply the client address.
	TrustedProxyCIDRs string
	// ManagedProxyCIDRs adds known host-bridge addresses from the deployment.
	ManagedProxyCIDRs string
	// RequiredProxyCIDRs identifies dedicated proxies that must send forwarding metadata.
	RequiredProxyCIDRs string
}

func Defaults() Config {
	return Config{
		StateDir:                     "data",
		SensorID:                     "edge-01",
		AllowLegacy:                  false,
		MaxNodes:                     20,
		SwarmSlots:                   24,
		ControlURL:                   "http://127.0.0.1:9000",
		TrialPort:                    9085,
		RetentionDays:                7,
		MaxEvents:                    100000,
		SSHLifecycleMaxEvents:        100000,
		SSHLifecycleMaxEventsPerNode: 100000,
		SpoolLimit:                   10000,
		RequestsPerMinute:            120,
		NotificationPerMinute:        30,
		SSHConnections:               64,
		SSHIdleSeconds:               300,
		SSHSessionSeconds:            1800,
		SSHRecording:                 true,
		SSHLifecycle:                 true,
		SSHPort:                      2222,
		HTTPPort:                     8080,
		AgentPort:                    9090,
		AgentEnabled:                 true,
		LLMDailyCalls:                200,
		LLMSessionCalls:              3,
		LLMTimeout:                   3 * time.Second,
		MinimumDiskMB:                64,
	}
}

func Load(stateDirOverride string) (Config, error) {
	value := Defaults()
	environment := make(map[string]string)
	for _, entry := range os.Environ() {
		key, raw, found := strings.Cut(entry, "=")
		if runtime.GOOS == "windows" {
			key = strings.ToUpper(key)
		}
		if found && strings.HasPrefix(key, "TRAP_") {
			environment[key] = raw
		}
	}
	if directory, ok := environment["TRAP_STATE_DIR"]; ok {
		value.StateDir = directory
	}
	if stateDirOverride != "" {
		value.StateDir = stateDirOverride
	}
	if err := loadEnvFile(value.StateDir, environment); err != nil {
		return Config{}, err
	}
	if err := loadEnvFile(".", environment); err != nil {
		return Config{}, err
	}
	if err := applyEnvironment(&value, environment); err != nil {
		return Config{}, err
	}
	if stateDirOverride != "" {
		value.StateDir = stateDirOverride
	}
	if err := value.Validate(); err != nil {
		return Config{}, err
	}
	return value, nil
}

// LoadDirectory loads one role's .env in isolation. A local site must never
// inherit credentials or listener settings from another deployment.
func LoadDirectory(directory string) (Config, error) {
	environment := make(map[string]string)
	if err := loadEnvFile(directory, environment); err != nil {
		return Config{}, err
	}
	value := Defaults()
	if err := applyEnvironment(&value, environment); err != nil {
		return Config{}, err
	}
	value.StateDir = directory
	return value, value.Validate()
}

func applyEnvironment(value *Config, environment map[string]string) error {
	stringsMap := map[string]*string{
		"TRAP_SIMFLOW_DIR":               &value.SimFlowDir,
		"TRAP_SIMFLOW_POSTGRES_FILE":     &value.SimFlowPostgresFile,
		"TRAP_SIMFLOW_SITE":              &value.SimFlowSite,
		"TRAP_SIMFLOW_GENERATION":        &value.SimFlowGeneration,
		"TRAP_WORLD_RUNTIME_ROOT":        &value.WorldRuntimeRoot,
		"TRAP_GEOIP_COUNTRY_DB":          &value.GeoIPCountryDB,
		"TRAP_GEOIP_ASN_DB":              &value.GeoIPASNDB,
		"TRAP_GEOIP_COUNTRY_SHA256":      &value.GeoIPCountrySHA256,
		"TRAP_GEOIP_ASN_SHA256":          &value.GeoIPASNSHA256,
		"TRAP_SOURCE_INDICATORS_FILE":    &value.SourceIndicatorsFile,
		"TRAP_SOURCE_INDICATORS_SHA256":  &value.SourceIndicatorsSHA256,
		"TRAP_ENTERPRISE_SITE":           &value.EnterpriseSite,
		"TRAP_ENTERPRISE_POLICY_FILE":    &value.EnterprisePolicyFile,
		"TRAP_ENTERPRISE_ZONES":          &value.EnterpriseZones,
		"TRAP_ENTERPRISE_OVERVIEW_DIR":   &value.EnterpriseOverviewDir,
		"TRAP_REGIONAL_REVIEW_CONFIG":    &value.RegionalReviewConfig,
		"TRAP_REGIONAL_ACTIVITY_CONFIG":  &value.RegionalActivityConfig,
		"TRAP_RECOVERY_REPLICA":          &value.RecoveryReplica,
		"TRAP_OPERATOR_OIDC_FILE":        &value.OperatorOIDCFile,
		"TRAP_NOTIFICATION_MAIL_FILE":    &value.NotificationMailFile,
		"TRAP_NOTIFICATION_HANDOFF_FILE": &value.NotificationHandoffFile,
		"TRAP_STATUS_TEMPLATE_FILE":      &value.StatusTemplateFile,
		"TRAP_STATE_DIR":                 &value.StateDir, "TRAP_ADMIN_TOKEN": &value.AdminToken, "TRAP_APPROVER_TOKEN": &value.ApproverToken, "TRAP_WEBHOOK_ALLOWED_CIDRS": &value.WebhookAllowedCIDRs,
		"TRAP_SENSOR_TOKEN": &value.SensorToken, "TRAP_PRIVACY_KEY": &value.PrivacyKey,
		"TRAP_CORRELATION_KEY":       &value.CorrelationKey,
		"TRAP_CASE_SIGNING_KEY_FILE": &value.CaseSigningKeyFile,
		"TRAP_AUDIT_KEY":             &value.AuditKey, "TRAP_SENSOR_ID": &value.SensorID,
		"TRAP_NODE_ID": &value.NodeID, "TRAP_PERSONA_SEED": &value.PersonaSeed,
		"TRAP_AGENT_TRUSTED_PEER":   &value.AgentTrustedPeer,
		"TRAP_NARRATIVE_PROFILE":    &value.NarrativeProfile,
		"TRAP_WORKFLOW_SSH_ADDRESS": &value.WorkflowSSHAddress, "TRAP_WORKFLOW_MCP_URL": &value.WorkflowMCPURL,
		"TRAP_SCENARIO_BUNDLE": &value.ScenarioBundle, "TRAP_SCENARIO_ROLE": &value.ScenarioRole,
		"TRAP_EVIDENCE_KEY": &value.EvidenceKey, "TRAP_CONTROL_URL": &value.ControlURL,
		"TRAP_CONTROL_CA": &value.ControlCA, "TRAP_CONTROL_TLS_CERT": &value.ControlTLSCert,
		"TRAP_CONTROL_TLS_KEY": &value.ControlTLSKey, "TRAP_LLM_URL": &value.LLMURL,
		"TRAP_REVIEW_URL": &value.ReviewURL, "TRAP_REVIEW_MODEL": &value.ReviewModel,
		"TRAP_REVIEW_ALIAS": &value.ReviewAlias, "TRAP_REVIEW_KEY": &value.ReviewKey,
		"TRAP_SENSOR_TLS_CERT": &value.SensorTLSCert, "TRAP_SENSOR_TLS_KEY": &value.SensorTLSKey,
		"TRAP_SENSOR_TLS_CA":  &value.SensorTLSCA,
		"TRAP_TRIAL_TLS_CERT": &value.TrialTLSCert, "TRAP_TRIAL_TLS_KEY": &value.TrialTLSKey,
		"TRAP_LLM_MODEL": &value.LLMModel, "TRAP_LLM_KEY": &value.LLMKey,
	}
	stringsMap["TRAP_TRUSTED_PROXY_CIDRS"] = &value.TrustedProxyCIDRs
	stringsMap["TRAP_MANAGED_PROXY_CIDRS"] = &value.ManagedProxyCIDRs
	stringsMap["TRAP_REQUIRED_PROXY_CIDRS"] = &value.RequiredProxyCIDRs
	for name, target := range stringsMap {
		if raw, ok := environment[name]; ok {
			*target = raw
		}
	}
	if raw, ok := environment["TRAP_REQUIRE_OPERATOR_OIDC"]; ok {
		if raw != "true" && raw != "false" {
			return errors.New("TRAP_REQUIRE_OPERATOR_OIDC must be true or false")
		}
		value.RequireOperatorOIDCSet, value.RequireOperatorOIDC = true, raw == "true"
	}
	bools := map[string]*bool{
		"TRAP_SIMFLOW_ENABLED":            &value.SimFlowEnabled,
		"TRAP_RETENTION_ARCHIVE_REQUIRED": &value.RetentionArchiveRequired,
		"TRAP_PILOT_COUNTERS":             &value.PilotCounters,
		"TRAP_REQUIRE_EVIDENCE_APPROVAL":  &value.RequireEvidenceApproval,
		"TRAP_PUBLICAI_OLLAMA":            &value.PublicAIOllama,
		"TRAP_SMTP_STARTTLS_ENABLED":      &value.SMTPStartTLS,
		"TRAP_ALLOW_LEGACY_SENSORS":       &value.AllowLegacy,
		"TRAP_CONTROL_ALLOW_HTTP":         &value.ControlAllowHTTP,
		"TRAP_WORKFLOW_CHAIN_ENABLED":     &value.WorkflowChainEnabled,
		"TRAP_HTTP_JOB_ENABLED":           &value.HTTPJobEnabled, "TRAP_SSH_JOB_ENABLED": &value.SSHJobEnabled,
		"TRAP_MCP_RESTORE_ENABLED": &value.MCPRestoreEnabled,
		"TRAP_MCP_ENABLED":         &value.MCPEnabled, "TRAP_SSH_RECORDING": &value.SSHRecording,
		"TRAP_SSH_LIFECYCLE":       &value.SSHLifecycle,
		"TRAP_SSH_REQUIRE_PLANTED": &value.SSHRequirePlanted,
		"TRAP_AGENT_ENABLED":       &value.AgentEnabled, "TRAP_LLM_ALLOW_HTTP": &value.LLMAllowHTTP,
		"TRAP_TRIAL_ALLOW_HTTP": &value.TrialAllowHTTP,
	}
	for name, target := range bools {
		if raw, ok := environment[name]; ok {
			parsed, err := strconv.ParseBool(raw)
			if err != nil {
				return fmt.Errorf("%s must be a boolean", name)
			}
			*target = parsed
		}
	}
	ints := map[string]*int{
		"TRAP_SWARM_SLOTS": &value.SwarmSlots,
		"TRAP_MAX_NODES":   &value.MaxNodes, "TRAP_RETENTION_DAYS": &value.RetentionDays,
		"TRAP_INGRESS_ADMISSION_SLO_BPS": &value.IngressAdmissionSLOBPS,
		"TRAP_INGRESS_HANDLER_SLO_BPS":   &value.IngressHandlerSLOBPS,
		"TRAP_EVIDENCE_ADMISSION_DAYS":   &value.EvidenceAdmissionDays,
		"TRAP_MAX_EVENTS":                &value.MaxEvents, "TRAP_SPOOL_LIMIT": &value.SpoolLimit,
		"TRAP_SSH_LIFECYCLE_MAX_EVENTS":          &value.SSHLifecycleMaxEvents,
		"TRAP_SSH_LIFECYCLE_MAX_EVENTS_PER_NODE": &value.SSHLifecycleMaxEventsPerNode,
		"TRAP_NOTIFICATION_PER_MINUTE":           &value.NotificationPerMinute,
		"TRAP_REQUESTS_PER_MINUTE":               &value.RequestsPerMinute,
		"TRAP_SSH_CONNECTIONS":                   &value.SSHConnections, "TRAP_SSH_IDLE_SECONDS": &value.SSHIdleSeconds,
		"TRAP_SSH_SESSION_SECONDS": &value.SSHSessionSeconds, "TRAP_SSH_PORT": &value.SSHPort,
		"TRAP_HTTP_PORT": &value.HTTPPort, "TRAP_AGENT_PORT": &value.AgentPort,
		"TRAP_TRIAL_PORT": &value.TrialPort,
		"TRAP_REDIS_PORT": &value.RedisPort, "TRAP_FTP_PORT": &value.FTPPort,
		"TRAP_MYSQL_PORT": &value.MySQLPort, "TRAP_SMTP_PORT": &value.SMTPPort,
		"TRAP_TELNET_PORT": &value.TelnetPort, "TRAP_STATUS_PORT": &value.StatusPort,
		"TRAP_LOCAL_DNS_PORT": &value.LocalDNSPort, "TRAP_LOCAL_POSTGRES_PORT": &value.LocalPostgresPort,
		"TRAP_PUBLICAI_LATENCY_MS": &value.PublicAILatencyMS,
		"TRAP_LLM_DAILY_CALLS":     &value.LLMDailyCalls,
		"TRAP_LLM_SESSION_CALLS":   &value.LLMSessionCalls, "TRAP_MINIMUM_DISK_MB": &value.MinimumDiskMB,
	}
	for name, target := range ints {
		if raw, ok := environment[name]; ok {
			parsed, err := strconv.Atoi(raw)
			if err != nil {
				return fmt.Errorf("%s must be an integer", name)
			}
			*target = parsed
		}
	}
	if raw, ok := environment["TRAP_REVIEW_TIMEOUT"]; ok {
		seconds, err := strconv.ParseFloat(raw, 64)
		if err != nil || !(seconds >= 0.001 && seconds <= MaxReviewTimeout.Seconds()) {
			return errors.New("TRAP_REVIEW_TIMEOUT must be between 0.001 and 120 seconds")
		}
		value.ReviewTimeout = time.Duration(seconds * float64(time.Second))
	}
	if raw, ok := environment["TRAP_LLM_TIMEOUT"]; ok {
		seconds, err := strconv.ParseFloat(raw, 64)
		if err != nil || !(seconds >= 0.001 && seconds <= 20) {
			return errors.New("TRAP_LLM_TIMEOUT must be between 0.001 and 20 seconds")
		}
		value.LLMTimeout = time.Duration(seconds * float64(time.Second))
	}
	return nil
}

func loadEnvFile(directory string, environment map[string]string) error {
	path := filepath.Join(directory, ".env")
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 1024), 64*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, raw, found := strings.Cut(line, "=")
		if !found || !strings.HasPrefix(key, "TRAP_") {
			continue
		}
		if runtime.GOOS == "windows" {
			key = strings.ToUpper(key)
		}
		if _, exists := environment[key]; exists {
			continue
		}
		raw = strings.Trim(strings.TrimSpace(raw), `"'`)
		environment[key] = raw
	}
	return scanner.Err()
}

var (
	reviewAliasPattern = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_-]{0,95}$")
	reviewModelPattern = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_.-]*(/[A-Za-z0-9][A-Za-z0-9_.-]*)*(:[A-Za-z0-9][A-Za-z0-9_.-]*)?$")
	reviewTokenPattern = regexp.MustCompile("^[A-Za-z0-9._~+/-]+=*$")
)

// ValidateReviewEndpoint is shared by config loading and standalone advice.
// Never return a parser error that could include userinfo or query values.
func ValidateReviewEndpoint(raw string) error {
	invalid := errors.New("TRAP_REVIEW_URL requires a literal loopback HTTP(S) address, port and path")
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#") || u.RawPath != "" ||
		!strings.HasPrefix(u.Path, "/") || u.EscapedPath() != u.Path {
		return invalid
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil || port == 0 {
		return invalid
	}
	ip, err := netip.ParseAddr(u.Hostname())
	if err != nil || ip.Zone() != "" || !ip.IsLoopback() {
		return invalid
	}
	return nil
}

const (
	DefaultReviewTimeout = 60 * time.Second
	MaxReviewTimeout     = 120 * time.Second
)

// ReviewCallTimeout applies to one managed review, assistant phase or plan.
// Background screening has its own shorter ceiling.
func (value Config) ReviewCallTimeout() time.Duration {
	if value.ReviewTimeout == 0 {
		return DefaultReviewTimeout
	}
	return value.ReviewTimeout
}

// ValidateReview requires a complete gateway configuration. A zero timeout
// inherits the caller's deadline. Gateway IDs are never used as audit aliases
// unless they already satisfy the restricted alias contract.
func (value Config) ValidateReview() error {
	if err := ValidateReviewEndpoint(value.ReviewURL); err != nil {
		return err
	}
	if len(value.ReviewModel) > 256 || !reviewModelPattern.MatchString(value.ReviewModel) {
		return errors.New("invalid or missing TRAP_REVIEW_MODEL")
	}
	if value.ReviewAlias != "" && !reviewAliasPattern.MatchString(value.ReviewAlias) {
		return errors.New("invalid TRAP_REVIEW_ALIAS")
	}
	if key := value.ReviewKey; key != "" && (len(key) > 4096 || !reviewTokenPattern.MatchString(key) ||
		key == value.ReviewAlias || key == value.ReviewModel) {
		return errors.New("invalid TRAP_REVIEW_KEY")
	}
	if d := value.ReviewTimeout; d != 0 && (d < time.Millisecond || d > MaxReviewTimeout) {
		return errors.New("invalid TRAP_REVIEW_TIMEOUT")
	}
	return nil
}

// ReviewRequested distinguishes missing settings from a partial configuration.
func (value Config) ReviewRequested() bool {
	return value.ReviewURL != "" || value.ReviewModel != "" || value.ReviewAlias != "" || value.ReviewKey != "" || value.ReviewTimeout != 0
}

func (value Config) ValidateSimFlow() error {
	if !value.SimFlowEnabled {
		return nil
	}
	dir := value.SimFlowDir
	if value.SimFlowPostgresFile != "" {
		if dir != "" {
			return errors.New("TRAP_SIMFLOW_POSTGRES_FILE and TRAP_SIMFLOW_DIR are mutually exclusive")
		}
		if _, err := enterprise.ParseBinding(value.EnterpriseSite); err != nil {
			return errors.New("PostgreSQL simulation requires a valid TRAP_ENTERPRISE_SITE")
		}
		dir = value.SimFlowPostgresFile
	}
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || filepath.Dir(dir) == dir ||
		strings.HasPrefix(dir, "//") || strings.HasPrefix(dir, `\\`) ||
		strings.ContainsAny(dir[len(filepath.VolumeName(dir)):], ":\x00\r\n") {
		return errors.New("simulation storage requires a canonical local absolute path")
	}
	if !nodePattern.MatchString(value.SimFlowSite) || !nodePattern.MatchString(value.SimFlowGeneration) {
		return errors.New("TRAP_SIMFLOW_SITE and TRAP_SIMFLOW_GENERATION require 1-32 lowercase letters, digits or hyphens, starting with a letter or digit")
	}
	return nil
}

func (value Config) Validate() error {
	if err := value.ValidateSimFlow(); err != nil {
		return err
	}
	if value.ReviewRequested() {
		if err := value.ValidateReview(); err != nil {
			return err
		}
	}
	if root := value.WorldRuntimeRoot; root != "" && (!filepath.IsAbs(root) || filepath.Clean(root) != root || strings.HasPrefix(root, "//") || strings.HasPrefix(root, `\\`)) {
		return errors.New("TRAP_WORLD_RUNTIME_ROOT requires a local absolute runtime directory")
	}
	if value.RegionalReviewConfig != "" && (!filepath.IsAbs(value.RegionalReviewConfig) || value.EnterprisePolicyFile == "" || value.EnterpriseSite == "") {
		return errors.New("TRAP_REGIONAL_REVIEW_CONFIG requires a private absolute configuration and enterprise site policy")
	}
	if value.RegionalActivityConfig != "" && (!filepath.IsAbs(value.RegionalActivityConfig) || value.EnterprisePolicyFile == "" || value.EnterpriseSite == "") {
		return errors.New("TRAP_REGIONAL_ACTIVITY_CONFIG requires a private absolute configuration and enterprise site policy")
	}
	if value.EnterpriseOverviewDir != "" && (!filepath.IsAbs(value.EnterpriseOverviewDir) || value.EnterprisePolicyFile == "") {
		return errors.New("TRAP_ENTERPRISE_OVERVIEW_DIR requires a private absolute directory and enterprise policy")
	}
	if value.EnterpriseSite == "" && (value.EnterprisePolicyFile != "" || value.EnterpriseZones != "") {
		return errors.New("enterprise policy and zones require TRAP_ENTERPRISE_SITE")
	}
	if value.EnterpriseSite != "" {
		if _, err := enterprise.Zones(value.EnterpriseZones); err != nil {
			return errors.New("invalid TRAP_ENTERPRISE_ZONES")
		}
		if _, err := enterprise.ParseBinding(value.EnterpriseSite); err != nil {
			return errors.New("invalid TRAP_ENTERPRISE_SITE")
		}
	}
	if value.MinimumDiskMB < 0 || int64(value.MinimumDiskMB) > math.MaxInt64>>20 {
		return errors.New("TRAP_MINIMUM_DISK_MB must be a nonnegative MiB value representable in bytes")
	}
	if value.ApproverToken != "" && (len(value.ApproverToken) < 32 || value.ApproverToken == value.AdminToken || value.ApproverToken == value.SensorToken) {
		return errors.New("approver token must be distinct and at least 32 characters")
	}
	if value.MaxNodes < 1 || value.MaxNodes > enterprise.PlanNodeLimit {
		return fmt.Errorf("TRAP_MAX_NODES must be between 1 and %d", enterprise.PlanNodeLimit)
	}
	if value.SwarmSlots < 0 || value.SwarmSlots > 64 {
		return errors.New("TRAP_SWARM_SLOTS must be between 0 and 64")
	}
	if value.SSHLifecycleMaxEvents < 3 || value.SSHLifecycleMaxEvents > 10000000 ||
		value.SSHLifecycleMaxEventsPerNode < 3 || value.SSHLifecycleMaxEventsPerNode > value.SSHLifecycleMaxEvents {
		return errors.New("SSH lifecycle capacities must be between 3 and 10000000; per-node capacity must not exceed global capacity")
	}
	if value.EvidenceAdmissionDays < 0 || value.EvidenceAdmissionDays > value.RetentionDays {
		return errors.New("TRAP_EVIDENCE_ADMISSION_DAYS must be zero or within the retention period")
	}
	if value.IngressAdmissionSLOBPS < 0 || value.IngressAdmissionSLOBPS > 10000 ||
		value.IngressHandlerSLOBPS < 0 || value.IngressHandlerSLOBPS > 10000 {
		return errors.New("ingress SLO targets must be between 0 and 10000 basis points (0 disables the objective)")
	}
	if value.RetentionDays < 1 || value.RetentionDays > 365 ||
		value.MaxEvents < 100 || value.MaxEvents > 10000000 ||
		value.SpoolLimit < 10 || value.SpoolLimit > 100000 ||
		value.RequestsPerMinute < 1 || value.RequestsPerMinute > 10000 ||
		value.NotificationPerMinute < 1 || value.NotificationPerMinute > 600 {
		return errors.New("configured capacity or rate limit is outside its supported range")
	}
	if value.SSHPort < 1 || value.SSHPort > 65535 || value.HTTPPort < 1 || value.HTTPPort > 65535 ||
		value.AgentPort < 1 || value.AgentPort > 65535 || value.TrialPort < 1 || value.TrialPort > 65535 {
		return errors.New("invalid listener port")
	}
	usedPorts := map[int]int{value.HTTPPort: 1, value.SSHPort: 1, value.AgentPort: 1, value.TrialPort: 1}
	if value.StatusPort != 0 && value.StatusTemplateFile == "" {
		return errors.New("TRAP_STATUS_PORT requires TRAP_STATUS_TEMPLATE_FILE")
	}
	if file := value.StatusTemplateFile; file != "" && ((value.StatusPort == 0 && value.TelnetPort == 0) || !filepath.IsAbs(file) || filepath.Clean(file) != file ||
		strings.HasPrefix(filepath.FromSlash(file), `\\`) || strings.Contains(file[len(filepath.VolumeName(file)):], ":") || !strings.HasSuffix(file, ".status.json")) {
		return errors.New("TRAP_STATUS_TEMPLATE_FILE requires an enabled status or Telnet listener and an absolute local *.status.json path")
	}
	for _, port := range []int{value.RedisPort, value.FTPPort, value.MySQLPort, value.SMTPPort, value.TelnetPort, value.StatusPort, value.LocalDNSPort, value.LocalPostgresPort} {
		if port == 0 {
			continue
		}
		if port < 1 || port > 65535 {
			return errors.New("invalid lure listener port")
		}
		if usedPorts[port] > 0 {
			return errors.New("configured listener ports must be distinct")
		}
		usedPorts[port] = 1
	}
	if len(usedPorts) < 4 || value.HTTPPort == value.SSHPort || value.HTTPPort == value.AgentPort ||
		value.HTTPPort == value.TrialPort || value.SSHPort == value.AgentPort ||
		value.SSHPort == value.TrialPort || value.AgentPort == value.TrialPort {
		return errors.New("configured listener ports must be distinct")
	}
	if value.SSHConnections < 1 || value.SSHConnections > 1024 ||
		value.SSHIdleSeconds < 1 || value.SSHSessionSeconds < 1 {
		return errors.New("invalid SSH resource limit")
	}
	if value.WorkflowChainEnabled {
		if !value.HTTPJobEnabled && !value.SSHJobEnabled && !value.MCPEnabled {
			return errors.New("workflow chain requires at least one enabled HTTP, SSH, or MCP workflow service")
		}
		host, port, sshErr := net.SplitHostPort(value.WorkflowSSHAddress)
		portNumber, portErr := strconv.Atoi(port)
		mcp, mcpErr := url.Parse(value.WorkflowMCPURL)
		if value.NodeID == "" || sshErr != nil || host == "" || strings.ContainsAny(host, "/ @\t\r\n") ||
			portErr != nil || portNumber < 1 || portNumber > 65535 ||
			mcpErr != nil || mcp.Hostname() == "" || mcp.User != nil || mcp.RawQuery != "" || mcp.Fragment != "" ||
			(mcp.Scheme != "https" && !(mcp.Scheme == "http" && isLoopbackHost(mcp.Hostname()))) ||
			mcp.Path != "/mcp" || mcp.RawPath != "" || mcp.ForceQuery {
			return errors.New("workflow chain requires a registered node, SSH host:port and HTTPS MCP URL ending in /mcp (HTTP loopback only)")
		}
	}
	if (value.HTTPJobEnabled || value.SSHJobEnabled) && value.NodeID == "" {
		return errors.New("business workflows require a registered node")
	}
	if value.MCPRestoreEnabled && value.NodeID == "" {
		return errors.New("TRAP_MCP_RESTORE_ENABLED requires a registered node")
	}
	if value.AgentTrustedPeer != "" {
		peer := net.ParseIP(value.AgentTrustedPeer)
		if peer == nil || !peer.IsPrivate() || peer.IsLoopback() {
			return errors.New("TRAP_AGENT_TRUSTED_PEER must be a private unicast IP address")
		}
	}
	if value.NodeID != "" && !nodePattern.MatchString(value.NodeID) {
		return errors.New("TRAP_NODE_ID is invalid")
	}
	if !sensorPattern.MatchString(value.SensorID) {
		return errors.New("TRAP_SENSOR_ID is invalid")
	}
	if value.CorrelationKey != "" && len(value.CorrelationKey) < 32 {
		return errors.New("TRAP_CORRELATION_KEY must be at least 32 characters")
	}
	if value.PersonaSeed != "" && !seedPattern.MatchString(value.PersonaSeed) {
		return errors.New("TRAP_PERSONA_SEED must be 64 lowercase hexadecimal characters")
	}
	if !narrative.ValidProfile(value.NarrativeProfile) {
		return errors.New("TRAP_NARRATIVE_PROFILE must be empty or ops-portal")
	}
	if value.PublicAILatencyMS < 0 || value.PublicAILatencyMS > 15000 {
		return errors.New("TRAP_PUBLICAI_LATENCY_MS must be between 0 and 15000")
	}
	if value.EvidenceKey != "" {
		if _, err := fernet.ParseKey(value.EvidenceKey); err != nil {
			return fmt.Errorf("TRAP_EVIDENCE_KEY: %w", err)
		}
	}
	for _, endpoint := range []struct{ name, raw string }{{"TRAP_CONTROL_URL", value.ControlURL}, {"TRAP_LLM_URL", value.LLMURL}} {
		if endpoint.raw == "" {
			continue
		}
		parsed, err := url.Parse(endpoint.raw)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") ||
			parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || strings.ContainsAny(endpoint.raw, " \t\r\n") {
			return fmt.Errorf("%s must be an absolute HTTP(S) URL without credentials, query, or fragment", endpoint.name)
		}
	}
	if value.LLMURL != "" {
		parsed, _ := url.Parse(value.LLMURL)
		if value.LLMModel == "" {
			return errors.New("TRAP_LLM_MODEL is required with TRAP_LLM_URL")
		}
		if parsed.Scheme != "https" && !value.LLMAllowHTTP {
			return errors.New("HTTP model endpoints require TRAP_LLM_ALLOW_HTTP=true")
		}
	}
	if (value.ControlTLSCert == "") != (value.ControlTLSKey == "") {
		return errors.New("TRAP_CONTROL_TLS_CERT and TRAP_CONTROL_TLS_KEY must be set together")
	}
	if err := value.ValidateSensorTLS(); err != nil {
		return err
	}
	if value.OperatorOIDCFile != "" && (value.NodeID != "" || value.ControlTLSCert == "" || !filepath.IsAbs(value.OperatorOIDCFile) || !strings.HasSuffix(value.OperatorOIDCFile, ".oidc.json")) {
		return errors.New("TRAP_OPERATOR_OIDC_FILE requires standalone control TLS and an absolute *.oidc.json path")
	}
	if value.RequireOperatorOIDC && value.OperatorOIDCFile == "" {
		return errors.New("TRAP_REQUIRE_OPERATOR_OIDC=true requires a standalone HTTPS control with TRAP_OPERATOR_OIDC_FILE")
	}
	if file := value.NotificationMailFile; file != "" && (value.NodeID != "" || !filepath.IsAbs(file) || filepath.Clean(file) != file ||
		strings.HasPrefix(filepath.FromSlash(file), `\\`) || strings.Contains(file[len(filepath.VolumeName(file)):], ":") || !strings.HasSuffix(file, ".mail.json")) {
		return errors.New("TRAP_NOTIFICATION_MAIL_FILE requires standalone control and an absolute local *.mail.json path")
	}
	if file := value.NotificationHandoffFile; file != "" && (value.NodeID != "" || !filepath.IsAbs(file) || filepath.Clean(file) != file ||
		strings.HasPrefix(filepath.FromSlash(file), `\\`) || strings.Contains(file[len(filepath.VolumeName(file)):], ":") || !strings.HasSuffix(file, ".handoff.json")) {
		return errors.New("TRAP_NOTIFICATION_HANDOFF_FILE requires standalone control and an absolute local *.handoff.json path")
	}
	for _, file := range []string{value.GeoIPCountryDB, value.GeoIPASNDB} {
		if file != "" && (value.NodeID != "" || !filepath.IsAbs(file) || filepath.Clean(file) != file || strings.HasPrefix(filepath.FromSlash(file), `\\`) ||
			strings.Contains(file[len(filepath.VolumeName(file)):], ":") || !strings.HasSuffix(file, ".mmdb")) {
			return errors.New("GeoIP databases require standalone control and absolute local .mmdb paths")
		}
	}
	if value.GeoIPCountryDB != "" && strings.EqualFold(value.GeoIPCountryDB, value.GeoIPASNDB) {
		return errors.New("country and ASN databases must be separate")
	}
	for _, ref := range [][2]string{{value.GeoIPCountryDB, value.GeoIPCountrySHA256}, {value.GeoIPASNDB, value.GeoIPASNSHA256}} {
		if ref[1] != "" && (ref[0] == "" || !seedPattern.MatchString(ref[1])) {
			return errors.New("GeoIP SHA-256 requires its local database and a lowercase digest")
		}
	}
	if err := value.validateIndicators("control"); err != nil {
		return err
	}
	if (value.TrialTLSCert == "") != (value.TrialTLSKey == "") {
		return errors.New("TRAP_TRIAL_TLS_CERT and TRAP_TRIAL_TLS_KEY must be set together")
	}
	if control, _ := url.Parse(value.ControlURL); control != nil &&
		control.Scheme != "https" && !isLoopbackHost(control.Hostname()) && !value.ControlAllowHTTP {
		return errors.New("remote control connections require HTTPS")
	}
	if value.NodeID != "" {
		if value.PersonaSeed == "" {
			return errors.New("registered nodes require TRAP_PERSONA_SEED")
		}
		if value.SensorID != value.NodeID+"-http" && value.SensorID != value.NodeID+"-ssh" &&
			value.SensorID != value.NodeID+"-agent" {
			return errors.New("sensor identity does not belong to this node")
		}
	}
	return nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (value Config) validateIndicators(role string) error {
	file, pin := value.SourceIndicatorsFile, value.SourceIndicatorsSHA256
	if file == "" && pin == "" {
		return nil
	}
	if role != "control" || value.NodeID != "" || !filepath.IsAbs(file) || filepath.Clean(file) != file ||
		strings.HasPrefix(filepath.FromSlash(file), `\\`) || strings.Contains(file[len(filepath.VolumeName(file)):], ":") ||
		!strings.HasSuffix(file, ".indicators.json") || !seedPattern.MatchString(pin) {
		return errors.New("offline source indicators require standalone control, an absolute local *.indicators.json path and a lowercase SHA-256")
	}
	return nil
}

// ValidateSensorTLS checks references without opening any files. A managed
// site resolves role-local file names before the sensor reads the contents.
func (value Config) ValidateSensorTLS() error {
	if value.SMTPStartTLS && (value.SMTPPort < 1 || value.SMTPPort > 65535 ||
		value.SensorTLSCert == "" || value.SensorTLSKey == "" || value.SensorTLSCA == "") {
		return errors.New("TRAP_SMTP_STARTTLS_ENABLED requires TRAP_SMTP_PORT and TRAP_SENSOR_TLS_CERT, TRAP_SENSOR_TLS_KEY, TRAP_SENSOR_TLS_CA")
	}
	if (value.SensorTLSCert == "") != (value.SensorTLSKey == "") || (value.SensorTLSCA != "" && value.SensorTLSCert == "") {
		return errors.New("TRAP_SENSOR_TLS_CERT and TRAP_SENSOR_TLS_KEY must be set together before TRAP_SENSOR_TLS_CA")
	}
	seen := make(map[string]bool)
	for _, path := range []string{value.SensorTLSCert, value.SensorTLSKey, value.SensorTLSCA} {
		if path == "" {
			continue
		}
		if strings.TrimSpace(path) != path || strings.ContainsAny(path, "\x00\r\n") || filepath.Clean(path) != path ||
			strings.HasPrefix(filepath.FromSlash(path), `\\`) || strings.Contains(path[len(filepath.VolumeName(path)):], ":") ||
			(!filepath.IsAbs(path) && (!filepath.IsLocal(path) || path == "." || filepath.Base(path) != path)) {
			return errors.New("sensor TLS requires local certificate file paths")
		}
		if runtime.GOOS == "windows" {
			path = strings.ToLower(path)
		}
		if seen[path] {
			return errors.New("sensor TLS files must be distinct")
		}
		seen[path] = true
	}
	return nil
}

func (value Config) RequireSecrets(role string) error {
	if value.RegionalActivityConfig != "" && role != "control" {
		return errors.New("regional internal activity authority requires control role")
	}
	if (value.LocalDNSPort != 0 || value.LocalPostgresPort != 0) && (role != "sensor" || value.NodeID == "" || value.SensorID != value.NodeID+"-http") {
		return errors.New("local protocol models require a registered HTTP sensor")
	}
	if value.RequireOperatorOIDC && role != "control" {
		return errors.New("required organization login is only available for standalone control")
	}
	if role != "sensor" && (value.SMTPStartTLS || value.SensorTLSCert != "" || value.SensorTLSKey != "" || value.SensorTLSCA != "") {
		return errors.New("sensor TLS settings require the sensor role")
	}
	if err := value.validateIndicators(role); err != nil {
		return err
	}
	if role != "sensor" && (value.TelnetPort != 0 || value.StatusPort != 0 || value.StatusTemplateFile != "") {
		return errors.New("status and Telnet listeners require a standalone sensor")
	}
	if value.NotificationHandoffFile != "" && (role != "control" || value.NodeID != "") {
		return errors.New("notification handoff requires standalone control")
	}
	if value.NotificationMailFile != "" && (role != "control" || value.NodeID != "") {
		return errors.New("notification mail requires standalone control")
	}
	if role != "control" && (value.GeoIPCountryDB != "" || value.GeoIPASNDB != "") {
		return errors.New("GeoIP databases require standalone control")
	}
	keys := []string{value.SensorToken, value.PrivacyKey}
	if role == "control" {
		keys = append(keys, value.AdminToken, value.AuditKey)
	}
	if role == "sensor" || role == "terminal" || role == "agent" {
		keys = append(keys, value.EvidenceKey)
	}
	seen := map[string]bool{}
	for _, key := range keys {
		if len(key) < 32 {
			return errors.New("distinct secrets of at least 32 characters required; run init")
		}
		if seen[key] {
			return errors.New("secrets must be distinct")
		}
		seen[key] = true
	}
	if value.AllowLegacy && value.SensorToken == value.AdminToken {
		return errors.New("legacy sensor and administrator tokens must differ")
	}
	return nil
}

func ValidNodeID(value string) bool { return nodePattern.MatchString(value) }
