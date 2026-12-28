package app

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/controlclient"
	"github.com/Coff0xc/sahara/internal/fleet"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/serviceaccount"
)

const (
	sitesFormat       = "sahara-sites-v1"
	sitesRoleHeader   = "X-Sahara-Service-Role"
	maxHealthDocument = 1 << 20
	maxObservedSites  = 16
)

var (
	errSitesInput     = errors.New("expected a private *.sites.json with distinct trusted HTTPS origins, pinned addresses and monitor accounts")
	errSitesOutput    = errors.New("cannot write a new private *.html report outside managed state")
	errSitesAttention = errors.New("one or more centers require review; check the per-site status")
	siteAlias         = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	siteMaterial      = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,79}\.(pem|token)$`)
	siteToken         = regexp.MustCompile(`^sa1\.[a-z][a-z0-9-]{0,31}\.[A-Z2-7]{52,90}$`)
)

type sitesProfile struct {
	Format string         `json:"format"`
	Sites  []siteEndpoint `json:"sites"`
}
type siteEndpoint struct {
	Alias   string `json:"alias"`
	Origin  string `json:"origin"`
	Address string `json:"address"`
	Root    string `json:"ca_file"`
	Account string `json:"account"`
	Token   string `json:"token_file"`
	Timeout int    `json:"timeout_seconds"`
}
type siteTarget struct {
	profile                 siteEndpoint
	dial, authority, secret string
	ca                      []byte
	failure                 string
}

// Keep the destination selected before sampling. A slow or unavailable
// center must not let a later directory replacement redirect the report.
type sitesOutputTarget struct {
	path   string
	parent os.FileInfo
}

func sitesDirectoryInfo(path string) (os.FileInfo, error) {
	dir, err := os.Open(path)
	if err != nil {
		return nil, errSitesOutput
	}
	defer dir.Close()
	// On Windows, an Lstat result alone can defer looking up the file ID
	// until SameFile. Obtain the identity from the open directory itself.
	info, err := dir.Stat()
	current, currentErr := os.Lstat(path)
	if err != nil || currentErr != nil || !current.IsDir() || !os.SameFile(info, current) || privatefile.CheckDirectory(path) != nil {
		return nil, errSitesOutput
	}
	return info, nil
}

func planSitesOutput(name string) (sitesOutputTarget, error) {
	path, err := fleetAdminPath(name, true)
	if err != nil || filepath.Ext(path) != ".html" || !outsideSitesHistory(path) || !separateUpdateRoot(path) {
		return sitesOutputTarget{}, errSitesOutput
	}
	parent, err := sitesDirectoryInfo(filepath.Dir(path))
	if err != nil {
		return sitesOutputTarget{}, errSitesOutput
	}
	return sitesOutputTarget{path: path, parent: parent}, nil
}

func (t sitesOutputTarget) unchanged(newOnly bool) bool {
	path, err := fleetAdminPath(t.path, newOnly)
	if err != nil || path != t.path || !outsideSitesHistory(path) || !separateUpdateRoot(path) {
		return false
	}
	parent, err := os.Lstat(filepath.Dir(path))
	return err == nil && os.SameFile(parent, t.parent)
}

func (t sitesOutputTarget) write(ctx context.Context, body []byte) error {
	if ctx.Err() != nil || !t.unchanged(true) || privatefile.WriteExclusive(t.path, body) != nil || !t.unchanged(false) || syncUpdateDir(filepath.Dir(t.path)) != nil {
		return errSitesOutput
	}
	if _, err := privatefile.StatRegular(t.path); err != nil {
		return errSitesOutput
	}
	return nil
}

func (ep siteEndpoint) target() (siteTarget, error) {
	var t siteTarget
	if !siteAlias.MatchString(ep.Alias) || !siteAlias.MatchString(ep.Account) || !fleet.ValidOrigin(ep.Origin) || ep.Timeout < 1 || ep.Timeout > 20 {
		return t, errSitesInput
	}
	for name, ext := range map[string]string{ep.Root: ".pem", ep.Token: ".token"} {
		if !siteMaterial.MatchString(name) || !filepath.IsLocal(name) || filepath.Ext(name) != ext {
			return t, errSitesInput
		}
	}
	if strings.EqualFold(ep.Root, ep.Token) {
		return t, errSitesInput
	}
	ip, err := netip.ParseAddr(ep.Address)
	if err != nil || ip.Zone() != "" || ip.Is4In6() || ip.String() != ep.Address || !ip.IsGlobalUnicast() && !ip.IsLoopback() {
		return t, errSitesInput
	}
	if ip.Is4() && (ip.As4()[0] == 0 || ip.As4()[0] >= 240) {
		return t, errSitesInput
	}
	u, _ := url.Parse(ep.Origin)
	host, port := u.Hostname(), u.Port()
	if port == "" {
		port = "443"
	}
	if raw, err := netip.ParseAddr(host); err == nil && raw != ip || host == "localhost" && !ip.IsLoopback() {
		return t, errSitesInput
	}
	t.profile, t.dial, t.authority = ep, net.JoinHostPort(ip.String(), port), net.JoinHostPort(host, port)
	return t, nil
}

func readSitesProfile(path string) ([]siteTarget, error) {
	if !strings.HasSuffix(path, ".sites.json") {
		return nil, errSitesInput
	}
	path, err := fleetAdminPath(path, false)
	if err != nil {
		return nil, errSitesInput
	}
	dir := filepath.Dir(path)
	raw, err := readUpdateFile(path, 64<<10)
	var profile sitesProfile
	if err != nil || !decodeFleetJSON(raw, &profile) || profile.Format != sitesFormat || len(profile.Sites) == 0 || len(profile.Sites) > maxObservedSites {
		return nil, errSitesInput
	}
	targets := make([]siteTarget, len(profile.Sites))
	seen := map[string]bool{}
	for i, ep := range profile.Sites {
		t, err := ep.target()
		if err != nil {
			return nil, err
		}
		for _, key := range []string{"alias/" + ep.Alias, "origin/" + t.authority, "token/" + strings.ToLower(ep.Token)} {
			if seen[key] {
				return nil, errSitesInput
			}
			seen[key] = true
		}
		targets[i] = t
	}
	// Read the whole profile before any network access. One broken trust
	// file stays local to its site; duplicate credential material is rejected.
	for i := range targets {
		t := &targets[i]
		ep := t.profile
		if seen["alias/"+ep.Account] {
			return nil, errSitesInput
		}
		secret, err := readUpdateFile(filepath.Join(dir, ep.Token), 130)
		token := strings.TrimSuffix(strings.TrimSuffix(string(secret), "\n"), "\r")
		clear(secret)
		if err != nil || len(token) > 128 || !siteToken.MatchString(token) || !strings.HasPrefix(token, "sa1."+ep.Account+".") {
			t.failure = "token_invalid"
			continue
		}
		digest := fleet.SHA256([]byte(token))
		if seen[digest] {
			return nil, errSitesInput
		}
		seen[digest] = true
		t.ca, err = readUpdateFile(filepath.Join(dir, ep.Root), fleet.MaxCABytes)
		if err != nil || fleet.CheckCA(t.ca, time.Now()) != nil {
			t.failure = "ca_invalid"
			continue
		}
		t.secret = token
	}
	return targets, nil
}

func (t siteTarget) observe(ctx context.Context) siteObservation {
	return t.observeHealth(ctx, nil)
}

func (t siteTarget) observeWith(ctx context.Context, capture func([]byte)) siteObservation {
	return t.observeHealth(ctx, func(raw []byte, center *observedCenter, _ http.Header) {
		if capture != nil && center.Readings != nil {
			capture(raw)
		}
	})
}

func (t siteTarget) observeHealth(ctx context.Context, capture func([]byte, *observedCenter, http.Header)) siteObservation {
	start := time.Now()
	fail := func(code string) siteObservation {
		return siteObservation{Alias: t.profile.Alias, Status: "unknown", Issues: []string{code}, ElapsedMS: time.Since(start).Milliseconds()}
	}
	if t.failure != "" {
		return fail(t.failure)
	}
	budget := time.Duration(t.profile.Timeout) * time.Second
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	client, err := controlclient.New(config.Config{ControlURL: t.profile.Origin, ControlPinnedCA: t.ca})
	if err != nil {
		return fail("ca_invalid")
	}
	defer client.CloseIdleConnections()
	// No proxy, name resolution, redirects, reused transport, cookies, alternate
	// trust roots or arbitrary URL paths. Keep the original hostname for TLS.
	tr := client.Transport.(*http.Transport)
	tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != t.authority || network != "tcp" {
			return nil, errSitesInput
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp", t.dial)
	}
	tr.ResponseHeaderTimeout = budget
	tr.TLSHandshakeTimeout = budget
	tr.MaxResponseHeaderBytes = 16 << 10
	tr.ForceAttemptHTTP2 = false
	tr.DisableKeepAlives = true
	tr.DisableCompression = true
	client.Timeout = budget
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.profile.Origin+"/api/v1/health", nil)
	if err != nil {
		return fail("config_invalid")
	}
	req.Header.Set("Authorization", "Bearer "+t.secret)
	req.Header.Set(sitesRoleHeader, serviceaccount.Monitor)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Cache-Control", "no-store")
	response, err := client.Do(req)
	if err != nil {
		var tlsErr *tls.CertificateVerificationError
		var netErr net.Error
		switch {
		case errors.Is(err, context.DeadlineExceeded) || errors.As(err, &netErr) && netErr.Timeout():
			return fail("timeout")
		case errors.As(err, &tlsErr):
			return fail("tls_untrusted")
		default:
			return fail("unavailable")
		}
	}
	defer response.Body.Close()
	if response.StatusCode >= 300 && response.StatusCode < 400 {
		return fail("redirect_refused")
	}
	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return fail("authorization_denied")
	case http.StatusTooManyRequests:
		return fail("rate_limited")
	default:
		return fail("unavailable")
	}
	h := response.Header.Values(sitesRoleHeader)
	if len(h) != 1 || h[0] != serviceaccount.Monitor {
		return fail("role_unconfirmed")
	}
	media, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || media != "application/json" || len(response.Header.Values("Content-Type")) != 1 || len(response.Header.Values("Content-Encoding")) > 0 ||
		response.ContentLength > maxHealthDocument || response.TLS == nil || len(response.TLS.PeerCertificates) == 0 {
		return fail("invalid_response")
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxHealthDocument+1))
	if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
		return fail("timeout")
	}
	if err != nil || len(raw) > maxHealthDocument || len(response.Trailer) > 0 {
		return fail("invalid_response")
	}
	result := summarizeCenter(raw, time.Now(), response.TLS.PeerCertificates[0].NotAfter)
	if capture != nil && result.Snapshot != nil {
		capture(raw, result.Snapshot, response.Header)
	}
	result.Alias = t.profile.Alias
	result.ElapsedMS = time.Since(start).Milliseconds()
	return result
}

func runSitesStatus(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("sites-status", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var file, html string
	var asJSON bool
	set := func(dst *string, name, usage string) {
		fs.Func(name, usage, func(s string) error {
			if *dst != "" || strings.TrimSpace(s) == "" {
				return errSitesInput
			}
			*dst = s
			return nil
		})
	}
	set(&file, "config", "private *.sites.json monitor profile")
	set(&html, "html", "new private static report (*.html)")
	fs.BoolFunc("json", "write redacted JSON to stdout", func(s string) error {
		if asJSON || s != "true" {
			return errSitesInput
		}
		asJSON = true
		return nil
	})
	err := fs.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		fs.SetOutput(stderr)
		fs.PrintDefaults()
		return nil
	}
	if err != nil || fs.NArg() != 0 || file == "" {
		return errSitesInput
	}
	var output sitesOutputTarget
	if html != "" {
		output, err = planSitesOutput(html)
		if err != nil {
			return err
		}
	}
	targets, err := readSitesProfile(file)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	r := sitesReport{Format: "sahara-sites-report-v1", Sites: make([]siteObservation, len(targets))}
	var wg sync.WaitGroup
	for i := range targets {
		wg.Go(func() { r.Sites[i] = targets[i].observe(ctx) })
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	r.Generated = time.Now().UTC().Truncate(time.Second)
	for _, site := range r.Sites {
		switch site.Status {
		case "ok":
			r.OK++
		case "warning":
			r.Warning++
		case "critical":
			r.Critical++
		default:
			r.Unknown++
		}
	}
	if html != "" {
		content, err := r.html()
		if err != nil || output.write(ctx, content) != nil {
			return errSitesOutput
		}
	}
	if asJSON {
		if err := json.NewEncoder(stdout).Encode(r); err != nil {
			return err
		}
	} else {
		if _, err := fmt.Fprintf(stdout, "Sahara 多中心只读检查  %s  正常 %d  关注 %d  严重 %d  未核验 %d\n", r.Generated.Format(time.RFC3339), r.OK, r.Warning, r.Critical, r.Unknown); err != nil {
			return err
		}
		for _, s := range r.Sites {
			if _, err := fmt.Fprintf(stdout, "%-20s  %s  %d ms  %s\n", s.Alias, siteLabel(s.Status), s.ElapsedMS, s.details()); err != nil {
				return err
			}
		}
	}
	if r.OK != len(targets) {
		return errSitesAttention
	}
	return nil
}
