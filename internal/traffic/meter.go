// Package traffic counts bytes and connection lifetimes on existing Sahara
// listeners. It never opens a socket or inspects payloads or endpoint names.
package traffic

import (
	"crypto/tls"
	"net"
	"net/http"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// Reading has a fixed schema. No labels are derived from network input.
type Reading struct {
	Protocol   string `json:"protocol"`
	Accepted   uint64 `json:"accepted"`
	Active     uint64 `json:"active"`
	Closed     uint64 `json:"closed"`
	Received   uint64 `json:"received_bytes"`
	Sent       uint64 `json:"sent_bytes"`
	DurationMS uint64 `json:"closed_duration_ms"`
	Rejected   uint64 `json:"rejected"`
	Limited    uint64 `json:"limited"`
	TLS12      uint64 `json:"tls12"`
	TLS13      uint64 `json:"tls13"`
	TLSOther   uint64 `json:"tls_other"`
}

type Snapshot []Reading

func allowed(role, protocol string) bool {
	switch role {
	case "http":
		switch protocol {
		case "http", "redis", "mysql", "smtp", "ftp", "telnet", "status":
			return true
		}
	case "ssh", "control":
		return protocol == role
	}
	return false
}

// Valid checks a report before accepting it into a registered role's slot.
func (s Snapshot) Valid(role string) bool {
	if len(s) == 0 || len(s) > 7 {
		return false
	}
	var prev string
	for _, r := range s {
		if !allowed(role, r.Protocol) || r.Protocol <= prev || max(r.Accepted, r.Closed, r.Active, r.DurationMS, r.Received, r.Sent, r.Limited, r.Rejected, r.TLS12, r.TLS13, r.TLSOther) > 1<<53-1 ||
			r.Closed+r.Active != r.Accepted || r.Closed == 0 && r.DurationMS != 0 ||
			r.Accepted == 0 && (r.Received != 0 || r.Sent != 0 || r.Limited != 0 || r.Rejected != 0) ||
			r.TLS12+r.TLS13+r.TLSOther > r.Accepted ||
			(r.Protocol != "control" && r.Protocol != "http" && r.TLS12+r.TLS13+r.TLSOther != 0) {
			return false
		}
		prev = r.Protocol
	}
	return true
}

// Meter is usable without initialization. Entries exist only for bound
// listeners. No per-client map or exported connection identifier is needed.
type Meter struct {
	mu   sync.Mutex
	rows map[string]*counter
}

type counter struct {
	r      Reading
	rx, tx atomic.Uint64
}

func (m *Meter) Listener(protocol string, source net.Listener) net.Listener {
	if source == nil || m == nil || !(allowed("http", protocol) || allowed("ssh", protocol) || allowed("control", protocol)) {
		return source
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rows == nil {
		m.rows = make(map[string]*counter)
	}
	row := m.rows[protocol]
	if row == nil {
		row = &counter{r: Reading{Protocol: protocol}}
		m.rows[protocol] = row
	}
	return &listener{Listener: source, meter: m, row: row}
}

func (m *Meter) Snapshot() Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out Snapshot
	for _, row := range m.rows {
		r := row.r
		r.Received, r.Sent = row.rx.Load(), row.tx.Load()
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Protocol < out[j].Protocol })
	return out
}

func (m *Meter) Reject(protocol string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if row := m.rows[protocol]; row != nil {
		row.r.Rejected++
	}
}

func (m *Meter) Limit(protocol string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if row := m.rows[protocol]; row != nil {
		row.r.Limited++
	}
}

type listener struct {
	net.Listener
	meter *Meter
	row   *counter
}

func (l *listener) Accept() (net.Conn, error) {
	raw, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	c := &connection{Conn: raw, listener: l, started: time.Now()}
	l.meter.mu.Lock()
	l.row.r.Accepted++
	l.row.r.Active++
	l.meter.mu.Unlock()
	return c, nil
}

type connection struct {
	net.Conn
	listener   *listener
	started    time.Time
	closed     sync.Once
	closeErr   error
	negotiated atomic.Bool
}

func (c *connection) Read(buf []byte) (int, error) {
	n, err := c.Conn.Read(buf)
	if n > 0 {
		c.listener.row.rx.Add(uint64(n))
	}
	return n, err
}

func (c *connection) Write(buf []byte) (int, error) {
	n, err := c.Conn.Write(buf)
	if n > 0 {
		c.listener.row.tx.Add(uint64(n))
	}
	return n, err
}

func (c *connection) CloseWrite() error {
	if half, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return half.CloseWrite()
	}
	return net.ErrClosed
}

func (c *connection) Close() error {
	c.closed.Do(func() {
		c.closeErr = c.Conn.Close()
		l := c.listener
		elapsed := time.Since(c.started).Milliseconds()
		l.meter.mu.Lock()
		l.row.r.Active--
		l.row.r.Closed++
		l.row.r.DurationMS += uint64(elapsed)
		l.meter.mu.Unlock()
	})
	return c.closeErr
}

// HTTPState runs on the HTTP server's TLS connection, above the raw socket
// meter. Keep-alive and multiplexed requests count one negotiated version.
func HTTPState(raw net.Conn, state http.ConnState) {
	if state != http.StateActive && state != http.StateClosed {
		return
	}
	secure, ok := raw.(*tls.Conn)
	if !ok {
		return
	}
	c, ok := secure.NetConn().(*connection)
	if !ok || c.negotiated.Load() {
		return
	}
	s := secure.ConnectionState()
	if !s.HandshakeComplete || c.negotiated.Swap(true) {
		return
	}
	l := c.listener
	l.meter.mu.Lock()
	defer l.meter.mu.Unlock()
	switch s.Version {
	case tls.VersionTLS12:
		l.row.r.TLS12++
	case tls.VersionTLS13:
		l.row.r.TLS13++
	default:
		l.row.r.TLSOther++
	}
}
