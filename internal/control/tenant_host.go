package control

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/siteprocess"
	"github.com/Coff0xc/sahara/internal/storage"
)

var ErrTenantCenter = errors.New("invalid or overlapping shared control tenant configuration")
var tenantHostLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

type TenantConfig struct {
	Host   string
	Config config.Config
}

type tenantControl struct {
	server      *Server
	tls         *tls.Config
	certificate certificateWindow
}

// TenantCenter routes one listener to independent, normally authenticated
// control servers. It shares no database, account registry or work queue.
type TenantCenter struct {
	tenants map[string]tenantControl
	tls     *tls.Config
	mu      sync.Mutex
	served  bool
}

func tenantHost(raw string) (string, bool) {
	host := strings.ToLower(raw)
	if len(host) == 0 || len(host) > 253 || net.ParseIP(host) != nil {
		return "", false
	}
	for _, label := range strings.Split(host, ".") {
		if !tenantHostLabel.MatchString(label) {
			return "", false
		}
	}
	return host, true
}

func requestTenantHost(raw string) (string, bool) {
	if strings.Contains(raw, ":") {
		host, port, err := net.SplitHostPort(raw)
		if err != nil {
			return "", false
		}
		value, err := strconv.Atoi(port)
		if err != nil || value < 1 || value > 65535 {
			return "", false
		}
		raw = host
	}
	return tenantHost(raw)
}

func tenantPathContains(parent, child string) bool {
	relative, err := filepath.Rel(parent, child)
	return err == nil && (relative == "." || filepath.IsLocal(relative))
}

// ValidateTenantConfigs is also called before the CLI acquires any writer
// leases. No two tenants may share a writable local source or credentials.
func ValidateTenantConfigs(configs []TenantConfig) error {
	if len(configs) < 2 {
		return ErrTenantCenter
	}
	var directories []string
	hosts := map[string]bool{}
	bindings := map[string]bool{}
	uniqueTenants := map[string]bool{}
	secrets := map[string]string{}
	for _, entry := range configs {
		host, ok := tenantHost(entry.Host)
		binding, err := enterprise.ParseBinding(entry.Config.EnterpriseSite)
		if !ok || host != entry.Host || hosts[host] || err != nil || bindings[binding.Key()] || entry.Config.Validate() != nil || entry.Config.RequireSecrets("control") != nil {
			return ErrTenantCenter
		}
		cfg := entry.Config
		// Physical replica and external regional authorities need their own
		// multi-tenant binding verification before they can join this host.
		if cfg.RecoveryReplica != "" || cfg.RegionalReviewConfig != "" || cfg.RegionalActivityConfig != "" {
			return ErrTenantCenter
		}
		dir, err := storage.CanonicalDirectory(cfg.StateDir)
		if err != nil {
			return ErrTenantCenter
		}
		for _, prior := range directories {
			if tenantPathContains(prior, dir) || tenantPathContains(dir, prior) {
				return ErrTenantCenter
			}
		}
		directories = append(directories, dir)
		hosts[host], bindings[binding.Key()], uniqueTenants[binding.Tenant] = true, true, true
		for _, secret := range []string{cfg.AdminToken, cfg.SensorToken, cfg.ApproverToken, cfg.AuditKey, cfg.PrivacyKey, cfg.CorrelationKey, cfg.EvidenceKey, cfg.LLMKey} {
			if secret == "" {
				continue
			}
			if owner, exists := secrets[secret]; exists && owner != host {
				return ErrTenantCenter
			}
			secrets[secret] = host
		}
	}
	if len(uniqueTenants) < 2 {
		return ErrTenantCenter
	}
	// Check sensitive and mutable paths against the canonical directory of
	// every other tenant, including external configuration file aliases.
	type pathUse struct {
		path  string
		owner int
	}
	var paths []pathUse
	for i, entry := range configs {
		cfg := entry.Config
		for _, path := range []string{cfg.GeoIPCountryDB, cfg.GeoIPASNDB, cfg.SourceIndicatorsFile, cfg.ControlTLSCert,
			cfg.ControlTLSKey, cfg.ScenarioBundle, cfg.StatusTemplateFile} {
			if path == "" {
				continue
			}
			if !filepath.IsAbs(path) {
				return ErrTenantCenter
			}
			resolved, err := filepath.EvalSymlinks(path)
			if err != nil {
				return ErrTenantCenter
			}
			for j, dir := range directories {
				if i != j && tenantPathContains(dir, resolved) {
					return ErrTenantCenter
				}
			}
		}
		for _, path := range []string{cfg.CaseSigningKeyFile, cfg.EnterprisePolicyFile, cfg.OperatorOIDCFile, cfg.EnterpriseOverviewDir,
			cfg.NotificationMailFile, cfg.NotificationHandoffFile} {
			if path == "" {
				continue
			}
			if !filepath.IsAbs(path) {
				return ErrTenantCenter
			}
			resolved, err := filepath.EvalSymlinks(path)
			if err != nil {
				return ErrTenantCenter
			}
			for j, dir := range directories {
				if i != j && (tenantPathContains(dir, resolved) || tenantPathContains(resolved, dir)) {
					return ErrTenantCenter
				}
			}
			for _, prior := range paths {
				if prior.owner != i && (tenantPathContains(prior.path, resolved) || tenantPathContains(resolved, prior.path)) {
					return ErrTenantCenter
				}
			}
			paths = append(paths, pathUse{resolved, i})
		}
	}
	return nil
}

func NewTenantCenter(ctx context.Context, configs []TenantConfig) (*TenantCenter, error) {
	if err := ValidateTenantConfigs(configs); err != nil {
		return nil, err
	}
	center := &TenantCenter{tenants: make(map[string]tenantControl, len(configs))}
	complete := false
	defer func() {
		if !complete {
			_ = center.Close()
		}
	}()
	var TLSCount int
	caseKeys := map[string]bool{}
	for _, entry := range configs {
		server, err := New(ctx, entry.Config)
		if err != nil {
			return nil, err
		}
		center.tenants[entry.Host] = tenantControl{server: server}
		certificate, window, err := controlTLS(entry.Config.ControlTLSCert, entry.Config.ControlTLSKey)
		if err != nil {
			return nil, err
		}
		if certificate != nil {
			TLSCount++
			leaf := certificate.Certificates[0].Leaf
			if leaf == nil {
				leaf, err = x509.ParseCertificate(certificate.Certificates[0].Certificate[0])
				if err != nil {
					return nil, ErrTenantCenter
				}
			}
			if leaf.VerifyHostname(entry.Host) != nil || time.Now().Before(window.start) || !time.Now().Before(window.end) {
				return nil, ErrTenantCenter
			}
			certificate.MinVersion = tls.VersionTLS12
		}
		if server.sso != nil {
			origin, err := url.Parse(server.sso.Origin())
			if err != nil || origin.Hostname() != entry.Host || operatorOriginTLS(server.sso, certificate, window) != nil {
				return nil, ErrTenantCenter
			}
		}
		if len(server.caseSigningKey) == ed25519.PrivateKeySize {
			key := string(server.caseSigningKey.Public().(ed25519.PublicKey))
			if caseKeys[key] {
				return nil, ErrTenantCenter
			}
			caseKeys[key] = true
		}
		center.tenants[entry.Host] = tenantControl{server: server, tls: certificate, certificate: window}
	}
	if TLSCount != 0 && TLSCount != len(configs) {
		return nil, ErrTenantCenter
	}
	if TLSCount > 0 {
		center.tls = &tls.Config{MinVersion: tls.VersionTLS12, GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			host, ok := tenantHost(hello.ServerName)
			if entry, exists := center.tenants[host]; ok && exists {
				return entry.tls, nil
			}
			return nil, ErrTenantCenter
		}}
	}
	for _, entry := range center.tenants {
		binding, _ := enterprise.ParseBinding(entry.server.Config.EnterpriseSite)
		if err := entry.server.Store.BindSharedTenant(ctx, binding); err != nil {
			return nil, err
		}
	}
	complete = true
	return center, nil
}

func (c *TenantCenter) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, ok := requestTenantHost(r.Host)
		entry, found := c.tenants[host]
		if !ok || !found || c.tls != nil && (r.TLS == nil || !strings.EqualFold(r.TLS.ServerName, host)) {
			w.Header().Set("Cache-Control", "no-store")
			http.Error(w, "tenant endpoint unavailable", http.StatusMisdirectedRequest)
			return
		}
		entry.server.Handler.ServeHTTP(w, r)
	})
}

func (c *TenantCenter) Serve(ctx context.Context, address string) error {
	c.mu.Lock()
	if c.served {
		c.mu.Unlock()
		return ErrAlreadyServed
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil || c.tls == nil && !strings.EqualFold(host, "localhost") && !net.ParseIP(host).IsLoopback() {
		c.mu.Unlock()
		return ErrTenantCenter
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		c.mu.Unlock()
		return err
	}
	listener, err = siteprocess.Bind(ctx, listener)
	if err != nil {
		c.mu.Unlock()
		return err
	}
	defer listener.Close()
	c.served = true
	c.mu.Unlock()
	server := &http.Server{
		Handler: c.Handler(), TLSConfig: c.tls, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 15 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second,
		MaxHeaderBytes: 32 << 10, BaseContext: func(net.Listener) context.Context { return ctx },
	}
	if c.tls != nil {
		// The shared listener has no tenant identity before TLS negotiation.
		// Keep peer handshake details out of the shared process log.
		server.ErrorLog = log.New(io.Discard, "", 0)
	}
	workers, cancelWorkers := context.WithCancel(ctx)
	defer cancelWorkers()
	var wait []func()
	for _, entry := range c.tenants {
		value := entry.server
		value.lifecycleMu.Lock()
		value.served = true
		value.httpServer = server
		value.maintenanceCancel = cancelWorkers
		value.certificate = entry.certificate
		value.lifecycleMu.Unlock()
		wait = append(wait, value.startBackground(workers))
	}
	done := make(chan error, 1)
	go func() {
		if c.tls != nil {
			done <- server.ServeTLS(listener, "", "")
			return
		}
		done <- server.Serve(listener)
	}()
	var result error
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			result = err
		}
	case <-ctx.Done():
		cancelWorkers()
		shutdown, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		result = server.Shutdown(shutdown)
		cancel()
		if result != nil {
			_ = server.Close()
		}
	}
	cancelWorkers()
	for _, finish := range wait {
		finish()
	}
	for _, entry := range c.tenants {
		entry.server.lifecycleMu.Lock()
		entry.server.maintenanceCancel = nil
		entry.server.lifecycleMu.Unlock()
	}
	return result
}

func (c *TenantCenter) Close() error {
	var err error
	for _, entry := range c.tenants {
		err = errors.Join(err, entry.server.Close())
	}
	return err
}
