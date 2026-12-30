package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/nodes"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
)

const defaultLocalSite = "sahara-local"
const localSiteFormat = "sahara-local-v1"

var localRoles = [...]string{"control", "sensor", "terminal"}

// The manifest contains no credentials. Each process only needs its own .env.
type localSite struct {
	Format  string `json:"format"`
	NodeID  string `json:"node_id"`
	Control int    `json:"control_port"`
	HTTP    int    `json:"http_port"`
	SSH     int    `json:"ssh_port"`
}

func (s localSite) validate() error {
	if s.Format != localSiteFormat || !config.ValidNodeID(s.NodeID) {
		return errors.New("invalid site format or node ID (use 1-32 lowercase letters, numbers or hyphens, starting with a letter or number)")
	}
	if s.Control < 1 || s.Control > 65535 || s.Control == s.HTTP || s.Control == s.SSH {
		return errors.New("choose a separate control port between 1 and 65535")
	}
	cfg := config.Defaults()
	cfg.HTTPPort, cfg.SSHPort = s.HTTP, s.SSH
	return cfg.Validate()
}

func (s localSite) address(role string) string {
	ports := map[string]int{"control": s.Control, "sensor": s.HTTP, "terminal": s.SSH}
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(ports[role]))
}

func runSetup(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("setup", flag.ContinueOnError)
	flags.SetOutput(stderr)
	defaults := config.Defaults()
	site := localSite{Format: localSiteFormat}
	dir := flags.String("site", defaultLocalSite, "new private directory under an existing parent")
	flags.StringVar(&site.NodeID, "node-id", "edge-01", "local node ID")
	flags.IntVar(&site.Control, "control-port", 9000, "loopback control port")
	flags.IntVar(&site.HTTP, "http-port", defaults.HTTPPort, "loopback HTTP port")
	flags.IntVar(&site.SSH, "ssh-port", defaults.SSHPort, "loopback SSH port")
	maxNodes := flags.Int("max-nodes", defaults.MaxNodes, "site registration limit (1-64)")
	swarmSlots := flags.Int("swarm-slots", defaults.SwarmSlots, "read-only routes on the loopback HTTP port (0-64)")
	var enableMCP, sensorHTTPS bool
	choice := func(name, description string, target *bool) {
		set := false
		flags.BoolFunc(name, description, func(value string) error {
			if set || (value != "true" && value != "false") {
				return fmt.Errorf("specify --%s once, optionally with =true or =false", name)
			}
			set, *target = true, value == "true"
			return nil
		})
	}
	choice("enable-mcp", "enable the synthetic MCP endpoints on the existing loopback sensor port", &enableMCP)
	choice("sensor-https", "use HTTPS on the loopback sensor port with a new private 90-day certificate", &sensorHTTPS)
	requireApproval := flags.Bool("require-evidence-approval", false, "require separate named evidence and approval accounts for raw evidence")
	interactive := flags.Bool("interactive", false, "prompt for directory, node and listener ports")
	asJSON := flags.Bool("json", false, "print only the non-secret site manifest on success")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || (*interactive && *asJSON) {
		return errors.New("setup accepts only options; use --interactive or --json separately")
	}
	defaults.MaxNodes, defaults.SwarmSlots = *maxNodes, *swarmSlots
	if err := defaults.Validate(); err != nil {
		return err
	}
	if *interactive {
		if _, err := fmt.Fprintln(stderr, "请选择程序目录外的本机私有位置。若使用含空格的路径，请直接输入完整路径，不要加引号。"); err != nil {
			return err
		}
		if err := site.prompt(stdin, stderr, dir, enableMCP, sensorHTTPS); err != nil {
			return err
		}
	}
	if strings.TrimSpace(*dir) == "" || !utf8.ValidString(*dir) || strings.IndexFunc(*dir, unicode.IsControl) >= 0 {
		return errors.New("setup requires a new site directory")
	}
	if err := site.validate(); err != nil {
		return err
	}
	root, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	if !*interactive && setupInsideProgram(root) {
		if _, err := fmt.Fprintln(stderr, setupLocationNotice); err != nil {
			return err
		}
	}
	if err = checkLocalEnvironment(); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = privatefile.Mkdir(root); err != nil {
		if errors.Is(err, os.ErrExist) {
			return errors.New("site already exists; run doctor for an existing site or choose a new --site directory")
		}
		return fmt.Errorf("cannot create private site directory, check the parent: %w", err)
	}
	if err = site.provision(ctx, root, *requireApproval, enableMCP, sensorHTTPS, *maxNodes, *swarmSlots); err != nil {
		// Only remove the known files of this attempt. Never remove an existing
		// site, or recursively delete unrelated files placed here by another process.
		for _, name := range []string{"control.db-wal", "control.db-shm", "control.db-journal", "control.db"} {
			_ = os.Remove(filepath.Join(root, "control", name))
		}
		for _, role := range localRoles {
			_ = os.Remove(filepath.Join(root, role, ".env"))
			_ = os.Remove(filepath.Join(root, role))
		}
		if cleanup := os.Remove(root); cleanup != nil {
			return fmt.Errorf("%w; incomplete site retained, inspect it and retry with a new directory", err)
		}
		return err
	}
	if *asJSON {
		return json.NewEncoder(stdout).Encode(site)
	}
	if _, err = fmt.Fprintf(stdout, "已创建本机站点，服务尚未启动。\n站点目录  %s\n节点  %s\n", root, site.NodeID); err != nil {
		return err
	}
	if sensorHTTPS {
		if _, err = fmt.Fprintln(stdout, sensorHTTPSNotice); err != nil {
			return err
		}
	}
	if enableMCP {
		if err = site.showMCP(stdout, sensorHTTPS); err != nil {
			return err
		}
	}
	if err = showSetupNext(stdout, root, false); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "确认整站就绪后再登录。\n本机控制台  http://%s  Web 采集  %s  SSH 采集  %s\n管理员令牌位于站点的 control/.env 中，仅在本机控制台使用 TRAP_ADMIN_TOKEN。请勿分享令牌或配置。\n",
		site.address("control"), site.sensorOrigin(sensorHTTPS), site.address("terminal"))
	return err
}

func (s localSite) showMCP(out io.Writer, sensorHTTPS bool) error {
	origin := s.sensorOrigin(sensorHTTPS)
	_, err := fmt.Fprintf(out, "站点启动后，同机用户可通过现有 Web 采集端口访问 MCP 合成目录，交互会留痕。请勿提交真实资料或密钥。\n只读发现与资源  %s/mcp/readonly\n兼容会话与合成工具  %s/mcp\n", origin, origin)
	return err
}

func (s *localSite) prompt(stdin io.Reader, out io.Writer, dir *string, enableMCP, sensorHTTPS bool) error {
	scanner := bufio.NewScanner(stdin)
	ask := func(label, initial string) (string, error) {
		fmt.Fprintf(out, "%s [%s]: ", label, initial)
		if !scanner.Scan() {
			return "", errors.New("setup input ended before confirmation")
		}
		if v := strings.TrimSpace(scanner.Text()); v != "" {
			return v, nil
		}
		return initial, nil
	}
	var err error
	if *dir, err = ask("New site directory", *dir); err != nil {
		return err
	}
	if root, err := filepath.Abs(*dir); err == nil && setupInsideProgram(root) {
		if _, err := fmt.Fprintln(out, setupLocationNotice+" 可在最后一步直接回车取消。"); err != nil {
			return err
		}
	}
	if s.NodeID, err = ask("Node ID", s.NodeID); err != nil {
		return err
	}
	for _, p := range []struct {
		name string
		port *int
	}{{"Control", &s.Control}, {"HTTP", &s.HTTP}, {"SSH", &s.SSH}} {
		raw, err := ask(p.name+" port on 127.0.0.1", strconv.Itoa(*p.port))
		if err != nil {
			return err
		}
		if *p.port, err = strconv.Atoi(raw); err != nil {
			return errors.New("port must be an integer")
		}
	}
	if err := s.validate(); err != nil {
		return err
	}
	if sensorHTTPS {
		if _, err := fmt.Fprintln(out, sensorHTTPSNotice); err != nil {
			return err
		}
	}
	if enableMCP {
		if err := s.showMCP(out, sensorHTTPS); err != nil {
			return err
		}
	}
	answer, err := ask("Create this local site without starting services? (yes/no)", "no")
	if err != nil {
		return err
	}
	if !strings.EqualFold(answer, "yes") && !strings.EqualFold(answer, "y") {
		return errors.New("setup canceled before writing any files")
	}
	return nil
}

func (s localSite) provision(ctx context.Context, root string, requireApproval, enableMCP, sensorHTTPS bool, maxNodes, swarmSlots int) error {
	return s.provisionWithPlan(ctx, root, requireApproval, enableMCP, sensorHTTPS, maxNodes, swarmSlots, nil)
}

func (s localSite) provisionWithPlan(ctx context.Context, root string, requireApproval, enableMCP, sensorHTTPS bool, maxNodes, swarmSlots int, prepare func(config.Config) error) (result error) {
	for _, role := range localRoles {
		if err := privatefile.Mkdir(filepath.Join(root, role)); err != nil {
			return err
		}
	}
	secrets, err := newSecrets(5)
	if err != nil {
		return err
	}
	controlURL := "http://" + s.address("control")
	doc := fmt.Sprintf("TRAP_ADMIN_TOKEN=%s\nTRAP_APPROVER_TOKEN=%s\nTRAP_SENSOR_TOKEN=%s\n"+
		"TRAP_PRIVACY_KEY=%s\nTRAP_AUDIT_KEY=%s\nTRAP_CONTROL_URL=%s\n"+
		"TRAP_ALLOW_LEGACY_SENSORS=false\nTRAP_HTTP_PORT=%d\nTRAP_SSH_PORT=%d\n",
		secrets[0], secrets[1], secrets[2], secrets[3], secrets[4], controlURL, s.HTTP, s.SSH)
	doc += fmt.Sprintf("TRAP_MAX_NODES=%d\n", maxNodes)
	if requireApproval {
		doc += "TRAP_REQUIRE_EVIDENCE_APPROVAL=true\n"
	}
	if err := privatefile.WriteExclusive(filepath.Join(root, "control", ".env"), []byte(doc)); err != nil {
		return err
	}
	cfg, err := s.roleConfig(root, "control")
	if err != nil {
		return err
	}
	db, err := store.Open(ctx, filepath.Join(cfg.StateDir, "control.db"), cfg.AuditKey)
	if err != nil {
		return err
	}
	deployment, err := s.register(ctx, db, cfg)
	if err = errors.Join(err, db.Close()); err != nil {
		return err
	}
	for _, role := range []string{"sensor", "terminal"} {
		wantMCP := role == "sensor" && enableMCP
		sensorID := s.NodeID + "-http"
		if role == "terminal" {
			sensorID = s.NodeID + "-ssh"
		}
		var data strings.Builder
		for _, line := range strings.Split(deployment, "\n") {
			name, _, found := strings.Cut(line, "=")
			if !found || !strings.HasPrefix(name, "TRAP_") {
				continue
			}
			switch name {
			case "TRAP_SENSOR_ID":
				line = name + "=" + sensorID
			case "TRAP_HTTP_PORT":
				line = name + "=" + strconv.Itoa(s.HTTP)
			case "TRAP_SSH_PORT":
				line = name + "=" + strconv.Itoa(s.SSH)
			case "TRAP_MCP_ENABLED":
				line = name + "=" + strconv.FormatBool(wantMCP)
			case "TRAP_SSH_RECORDING":
				line = name + "=false"
			}
			fmt.Fprintln(&data, line)
		}
		if role == "sensor" {
			fmt.Fprintf(&data, "TRAP_SWARM_SLOTS=%d\n", swarmSlots)
		}
		if sensorHTTPS && role == "sensor" {
			rollback, err := provisionSensorHTTPSWithRollback(filepath.Join(root, role))
			if err != nil {
				return err
			}
			defer func() {
				if result != nil {
					rollback()
				}
			}()
			data.WriteString(sensorHTTPSEnv)
		}
		if err := privatefile.WriteExclusive(filepath.Join(root, role, ".env"), []byte(data.String())); err != nil {
			return err
		}
		local, err := s.roleConfig(root, role)
		if err != nil {
			return err
		}
		if (local.SensorTLSCert != "") != (sensorHTTPS && role == "sensor") {
			return errors.New("generated HTTPS settings do not match the selected local profile")
		}
		if local.SensorTLSCert != "" {
			if _, err := siteSensorCertificate(local, time.Now()); err != nil {
				return err
			}
		}
		if local.MCPEnabled != wantMCP || local.MCPRestoreEnabled {
			return errors.New("generated MCP settings do not match the selected local profile")
		}
	}
	if prepare != nil {
		if err := prepare(cfg); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Publish the manifest last. Interrupted setup is never accepted by serve.
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return privatefile.WriteExclusive(filepath.Join(root, "site.json"), append(raw, '\n'))
}

func (s localSite) register(ctx context.Context, db *store.Store, cfg config.Config) (string, error) {
	registry, err := nodes.New(db, cfg.MaxNodes)
	if err != nil {
		return "", err
	}
	created, err := registry.Create(ctx, nodes.CreateInput{ID: s.NodeID, Label: "Local " + s.NodeID, ControlURL: cfg.ControlURL})
	if err != nil {
		return "", err
	}
	deployment, ok := created["deployment_env"].(string)
	if !ok || deployment == "" {
		return "", errors.New("node registration returned no deployment configuration")
	}
	return deployment, nil
}

func checkLocalEnvironment() error {
	// These are read directly by the control service outside config.Load.
	for _, key := range []string{"TRAP_AIDECOY_DATABASE", "TRAP_AIDECOY_GATEWAY", "TRAP_AIDECOY_EVIDENCE_KEY"} {
		if os.Getenv(key) != "" {
			return errors.New("unset external AI journal environment variables before using a local site")
		}
	}
	return nil
}

func localDirectory(path string) error {
	if privatefile.CheckDirectory(path) != nil {
		return errors.New("a private site directory is missing or has unsafe permissions")
	}
	return nil
}

func readLocalSite(root string) (localSite, error) {
	var site localSite
	if err := localDirectory(root); err != nil {
		return site, err
	}
	path := filepath.Join(root, "site.json")
	info, err := privatefile.StatRegular(path)
	if err != nil || info.Size() > 4096 {
		return site, errors.New("site manifest missing, incomplete or not private")
	}
	raw, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(raw, &site) != nil {
		return site, errors.New("invalid local site manifest")
	}
	return site, site.validate()
}

func (s localSite) roleConfig(root, role string) (config.Config, error) {
	if role != "control" && role != "sensor" && role != "terminal" {
		return config.Config{}, errors.New("local site supports only control, sensor and terminal")
	}
	dir := filepath.Join(root, role)
	if err := localDirectory(dir); err != nil {
		return config.Config{}, err
	}
	info, err := privatefile.StatRegular(filepath.Join(dir, ".env"))
	if err != nil || info.Size() > 64<<10 {
		return config.Config{}, errors.New("missing, oversized or non-private role .env")
	}
	cfg, err := config.LoadDirectory(dir)
	if err != nil || cfg.RequireSecrets(role) != nil {
		return config.Config{}, errors.New("invalid role configuration or missing required credentials")
	}
	if err := resolveSiteSensorTLS(&cfg, dir, role); err != nil {
		return config.Config{}, err
	}
	if cfg.OperatorOIDCFile != "" {
		return config.Config{}, errors.New("use a separate TLS control deployment for external single sign-on")
	}
	if cfg.NotificationMailFile != "" {
		return config.Config{}, errors.New("use a separate control deployment for notification mail")
	}
	if cfg.NotificationHandoffFile != "" {
		return config.Config{}, errors.New("use a separate control deployment for external handoffs")
	}
	if cfg.LocalDNSPort != 0 || cfg.LocalPostgresPort != 0 {
		return config.Config{}, errors.New("use a standalone HTTP sensor for managed loopback models")
	}
	if cfg.TelnetPort != 0 || cfg.StatusPort != 0 || cfg.StatusTemplateFile != "" {
		return config.Config{}, errors.New("use a standalone sensor for Telnet and status listeners")
	}
	if cfg.GeoIPCountryDB != "" || cfg.GeoIPASNDB != "" || cfg.SourceIndicatorsFile != "" || cfg.SourceIndicatorsSHA256 != "" {
		return config.Config{}, errors.New("use a separate control deployment for offline source context")
	}
	if cfg.HTTPPort != s.HTTP || cfg.SSHPort != s.SSH ||
		(cfg.ControlURL != "http://"+s.address("control") && cfg.ControlURL != "https://"+s.address("control")) ||
		cfg.AllowLegacy || cfg.ControlAllowHTTP || cfg.LLMURL != "" || cfg.RedisPort != 0 || cfg.MySQLPort != 0 || cfg.FTPPort != 0 || cfg.SMTPPort != 0 {
		return config.Config{}, errors.New("site listener, control URL or local-only settings do not match the profile")
	}
	if role == "control" {
		if cfg.NodeID != "" || cfg.ApproverToken == "" || (cfg.ControlTLSCert != "") != strings.HasPrefix(cfg.ControlURL, "https://") {
			return config.Config{}, errors.New("invalid local control identity or TLS configuration")
		}
	} else {
		suffix := "-http"
		if role == "terminal" {
			suffix = "-ssh"
		}
		if cfg.NodeID != s.NodeID || cfg.SensorID != s.NodeID+suffix || cfg.AdminToken != "" || cfg.AuditKey != "" || cfg.ApproverToken != "" || cfg.ControlTLSKey != "" || cfg.CorrelationKey == "" {
			return config.Config{}, errors.New("invalid local node identity or role separation")
		}
	}
	for _, path := range []*string{&cfg.ControlTLSCert, &cfg.ControlTLSKey, &cfg.ControlCA, &cfg.CaseSigningKeyFile, &cfg.ScenarioBundle} {
		if *path != "" && !filepath.IsAbs(*path) {
			*path = filepath.Join(dir, *path)
		}
	}
	return cfg, nil
}

func serveLocalRole(ctx context.Context, dir, role string) error {
	root, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	notify, _ := ctx.Value(siteReadyKey{}).(func() error)
	release, err := holdManagedAccess(root, "", notify == nil)
	if err != nil {
		return err
	}
	defer release()
	site, err := readLocalSite(root)
	if err != nil {
		return err
	}
	cfg, err := site.roleConfig(root, role)
	if err != nil {
		return err
	}
	address := site.address(role)
	ctx = siteRoleContext(ctx, root, role)
	switch role {
	case "control":
		if err := checkLocalEnvironment(); err != nil {
			return err
		}
		if _, err := privatefile.StatRegular(filepath.Join(cfg.StateDir, "control.db")); err != nil {
			return errors.New("control database missing or not private; restore it before starting")
		}
		return serveControl(ctx, cfg, address)
	case "sensor":
		return serveSensor(ctx, cfg, address)
	default:
		return serveTerminal(ctx, cfg, address)
	}
}
