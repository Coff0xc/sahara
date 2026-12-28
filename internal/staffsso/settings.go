// Package staffsso implements an opt-in OIDC relying party for a standalone
// TLS control service. It never discovers providers from browser input.
package staffsso

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
)

const CallbackPath = "/api/v1/operator/oidc/callback"

var (
	ErrSettings = errors.New("invalid OIDC settings; check the private *.oidc.json file, HTTPS endpoints and assurance policy")
	ErrFlow     = errors.New("OIDC authentication failed or expired")
	ErrCapacity = errors.New("OIDC authentication temporarily busy")
)

type Settings struct {
	Origin      string
	Issuer      string
	ClientID    string
	secret      string
	auth        string
	token       string
	keys        string
	acr         string
	amr         bool
	roots       *x509.CertPool
	rootsDigest [32]byte
}

// Read a flat, exact-key configuration. Unknown, case-folded and duplicate
// options can otherwise change the requested assurance or token destination.
func Load(path string) (Settings, error) {
	if !filepath.IsAbs(path) || !strings.HasSuffix(path, ".oidc.json") || privatefile.CheckDirectory(filepath.Dir(path)) != nil {
		return Settings{}, ErrSettings
	}
	f, err := storage.OpenPrivate(path)
	if err != nil {
		return Settings{}, ErrSettings
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 16385))
	if err != nil || len(data) > 16384 || !utf8.Valid(data) {
		return Settings{}, ErrSettings
	}
	defer clear(data)
	return parse(data)
}

func parse(data []byte) (Settings, error) {
	d := json.NewDecoder(bytes.NewReader(data))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return Settings{}, ErrSettings
	}
	var s Settings
	var caFile string
	fields := map[string]*string{
		"issuer_ca_file": &caFile,
		"origin":         &s.Origin, "issuer": &s.Issuer, "client_id": &s.ClientID, "client_secret": &s.secret,
		"authorization_endpoint": &s.auth, "token_endpoint": &s.token, "jwks_uri": &s.keys, "required_acr": &s.acr,
	}
	explicitAMR := false
	for d.More() {
		raw, err := d.Token()
		key, ok := raw.(string)
		if err != nil || !ok {
			return Settings{}, ErrSettings
		}
		value, err := d.Token()
		if err != nil {
			return Settings{}, ErrSettings
		}
		if key == "require_amr_mfa" {
			b, ok := value.(bool)
			if explicitAMR || !ok {
				return Settings{}, ErrSettings
			}
			explicitAMR, s.amr = true, b
			continue
		}
		field := fields[key]
		text, ok := value.(string)
		if key == "issuer_ca_file" && field != nil && ok && filepath.IsAbs(text) && len(text) <= 2048 {
			caFile = text
			delete(fields, key)
			continue
		}
		if field == nil || !ok || !asciiValue(text, 2048) {
			return Settings{}, ErrSettings
		}
		*field = text
		delete(fields, key)
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') {
		return Settings{}, ErrSettings
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return Settings{}, ErrSettings
	}
	// An explicit delegated MFA policy is required. By default require the
	// provider's signed MFA method, even if additional ACR was requested.
	if !explicitAMR {
		s.amr = true
	}
	if !s.amr && s.acr == "" || len(s.acr) > 256 || !asciiValue(s.ClientID, 256) || len(s.secret) < 16 || len(s.Issuer) > 1024 {
		return Settings{}, ErrSettings
	}
	origin, ok := httpsEndpoint(s.Origin)
	if !ok || origin.Path != "" {
		return Settings{}, ErrSettings
	}
	issuer, ok := httpsEndpoint(s.Issuer)
	if !ok || strings.EqualFold(issuer.Hostname(), origin.Hostname()) {
		return Settings{}, ErrSettings
	}
	if s.auth == s.token || s.auth == s.keys || s.token == s.keys {
		return Settings{}, ErrSettings
	}
	for _, raw := range []string{s.auth, s.token, s.keys} {
		u, ok := httpsEndpoint(raw)
		if !ok || u.Host != issuer.Host || u.Path == "" {
			return Settings{}, ErrSettings
		}
	}
	if caFile != "" {
		if !filepath.IsAbs(caFile) || privatefile.CheckDirectory(filepath.Dir(caFile)) != nil {
			return Settings{}, ErrSettings
		}
		file, err := storage.OpenPrivate(caFile)
		if err != nil {
			return Settings{}, ErrSettings
		}
		defer file.Close()
		body, err := io.ReadAll(io.LimitReader(file, (256<<10)+1))
		s.roots = x509.NewCertPool()
		if err != nil || len(body) > 256<<10 || !s.roots.AppendCertsFromPEM(body) {
			return Settings{}, ErrSettings
		}
		s.rootsDigest = sha256.Sum256(body)
	}
	return s, nil
}

func asciiValue(s string, max int) bool {
	if len(s) == 0 || len(s) > max {
		return false
	}
	for _, c := range s {
		if c < 0x21 || c > 0x7e {
			return false
		}
	}
	return true
}

func httpsEndpoint(raw string) (*url.URL, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Opaque != "" || strings.ContainsAny(raw, "\\?#%") ||
		u.String() != raw || strings.HasSuffix(u.Host, ":") || strings.HasSuffix(u.Hostname(), ".") || strings.Contains(u.Path, "//") {
		return nil, false
	}
	for _, part := range strings.Split(u.Path, "/") {
		if part == "." || part == ".." {
			return nil, false
		}
	}
	return u, true
}
