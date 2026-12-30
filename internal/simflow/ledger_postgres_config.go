package simflow

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/jackc/pgx/v5"
)

type ledgerPostgresSettings struct {
	Host     string `json:"host"`
	Port     uint16 `json:"port"`
	Database string `json:"database"`
	User     string `json:"user"`
	Password string `json:"password"`
	Schema   string `json:"schema"`
	CA       string `json:"ca_pem,omitempty"`
}

var ledgerPGName = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

func readLedgerPostgres(path string) (*ledgerPostgresSettings, error) {
	const limit = 64 << 10
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.HasPrefix(filepath.ToSlash(path), "//") ||
		strings.ContainsAny(path[len(filepath.VolumeName(path)):], ":\x00\r\n") || privatefile.CheckDirectory(filepath.Dir(path)) != nil {
		return nil, ErrLedgerUnavailable
	}
	info, err := privatefile.StatRegular(path)
	if err != nil || info.Size() > limit {
		return nil, ErrLedgerUnavailable
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, ErrLedgerUnavailable
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(actual, info) {
		return nil, ErrLedgerUnavailable
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	defer clear(data)
	if err != nil || len(data) > limit || int64(len(data)) != info.Size() || scenario.CheckJSON(data) != nil {
		return nil, ErrLedgerUnavailable
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	var settings ledgerPostgresSettings
	if d.Decode(&settings) != nil {
		return nil, ErrLedgerUnavailable
	}
	return &settings, nil
}

func (p *ledgerPostgresSettings) connection() (*pgx.ConnConfig, error) {
	ip, err := netip.ParseAddr(p.Host)
	if err != nil || ip.Zone() != "" || ip.Is4In6() || (!ip.IsPrivate() && !ip.IsLoopback()) ||
		p.Port < 1024 || !ledgerPGName.MatchString(p.Database) || !ledgerPGName.MatchString(p.User) ||
		!ledgerPGName.MatchString(p.Schema) || !strings.HasPrefix(p.Schema, "sahara_simflow_") ||
		len(p.Password) < 20 || len(p.Password) > 1024 || strings.ContainsAny(p.Password, "\x00\r\n") ||
		os.Getenv("PGSERVICE") != "" {
		return nil, ErrLedgerUnavailable
	}
	var secure *tls.Config
	if !ip.IsLoopback() || p.CA != "" {
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM([]byte(p.CA)) {
			return nil, ErrLedgerUnavailable
		}
		secure = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots, ServerName: ip.String()}
	}
	// Parse a constant with a nonempty placeholder to avoid service profiles,
	// passfile lookup and file-based TLS defaults. Never interpolate secrets.
	cfg, err := pgx.ParseConfig("host=127.0.0.1 port=5432 user=simflow dbname=postgres password=unused sslmode=disable sslnegotiation=postgres sslcertmode=disable connect_timeout=4 target_session_attrs=read-write require_auth=scram-sha-256 channel_binding=prefer")
	if err != nil {
		return nil, ErrLedgerUnavailable
	}
	cfg.Host, cfg.Port, cfg.Database, cfg.User, cfg.Password = ip.String(), p.Port, p.Database, p.User, p.Password
	cfg.TLSConfig, cfg.Fallbacks = secure, nil
	// Allow the text format's hex expansion, plus row framing.
	cfg.MaxProtocolMessageBodyLen = 2*maxLedgerSnapshot + 1024
	cfg.RuntimeParams = map[string]string{
		"search_path": p.Schema + ",pg_temp", "application_name": "sahara-simflow",
		"synchronous_commit": "on", "statement_timeout": "5000", "lock_timeout": "4000",
		"idle_in_transaction_session_timeout": "6000",
	}
	return cfg, nil
}
