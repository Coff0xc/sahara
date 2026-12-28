package lureproto

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"time"
)

const smtpHandshakeTimeout = 3 * time.Second

// This extra breakdown is local to the private sensor health report. The
// center's v1 heartbeat keeps its original, strictly validated shape.
type smtpUpgradeStats struct {
	Started      uint64 `json:"started"`
	TLS12        uint64 `json:"tls12"`
	TLS13        uint64 `json:"tls13"`
	Failed       uint64 `json:"failed"`
	TimedOut     uint64 `json:"timed_out"`
	AuthRefusals uint64 `json:"auth_refusals"`
}

// tls.Conn.Close sets its own write timeout for close_notify. It must never
// move the underlying connection's deadline past the original session limit.
type smtpTLSConn struct {
	net.Conn
	until time.Time
}

func (c smtpTLSConn) SetWriteDeadline(d time.Time) error {
	if d.IsZero() || d.After(c.until) {
		d = c.until
	}
	return c.Conn.SetWriteDeadline(d)
}

func (c *session) smtpHandshake() (*tls.Conn, error) {
	if err := c.allowed(); err != nil {
		return nil, err
	}
	until, ok := c.ctx.Deadline()
	if !ok || c.server.smtpTLS == nil {
		return nil, errPolicy
	}
	ctx, cancel := context.WithTimeout(c.ctx, smtpHandshakeTimeout)
	defer cancel()
	handshakeUntil, _ := ctx.Deadline()
	if err := c.conn.SetDeadline(handshakeUntil); err != nil {
		return nil, errors.New("SMTP TLS handshake deadline unavailable")
	}
	conn := tls.Server(smtpTLSConn{Conn: c.conn, until: until}, c.server.smtpTLS)
	s := c.server
	s.mu.Lock()
	s.smtpUpgrades.Started++
	s.mu.Unlock()
	err := conn.HandshakeContext(ctx)
	var ne net.Error
	timeout := err != nil && (errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.As(err, &ne) && ne.Timeout())
	s.mu.Lock()
	switch {
	case err != nil:
		s.smtpUpgrades.Failed++
		if timeout {
			s.smtpUpgrades.TimedOut++
		}
	case conn.ConnectionState().Version == tls.VersionTLS12:
		s.smtpUpgrades.TLS12++
	default:
		s.smtpUpgrades.TLS13++
	}
	s.mu.Unlock()
	if err != nil {
		if timeout {
			return nil, context.DeadlineExceeded
		}
		// Do not expose peer-controlled TLS errors or resume the SMTP parser.
		return nil, errors.New("SMTP TLS handshake failed")
	}
	// Restore the original session deadline after a successful handshake;
	// neither stage can extend the connection's lifetime.
	if err = c.conn.SetDeadline(until); err != nil {
		return nil, errors.New("SMTP TLS session deadline unavailable")
	}
	return conn, nil
}
