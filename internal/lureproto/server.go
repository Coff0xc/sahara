// Package lureproto serves bounded, read-only synthetic protocol fixtures.
// It never forwards client input or opens a data connection.
package lureproto

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/Coff0xc/sahara/internal/sensor"
)

const (
	maxLine      = 512
	maxCommand   = 8192
	maxCommands  = 32
	maxConn      = 64
	readDeadline = 8 * time.Second
)

type bound struct {
	kind     string
	listener net.Listener
}

// Server hosts optional lure protocol listeners on the HTTP sensor process.
// A Server has one Serve lifetime. Close waits for every session to finish.
type Server struct {
	Runtime   *sensor.Runtime
	bound     []bound
	timeout   time.Duration
	stop      chan struct{}
	closeOnce sync.Once
	closeErr  error
	workers   sync.WaitGroup

	mu           sync.Mutex
	cancel       context.CancelFunc
	active       map[net.Conn]struct{}
	stats        map[string]*ProtocolStats
	status       statusTemplate
	smtpTLS      *tls.Config
	smtpUpgrades smtpUpgradeStats
}

// ProtocolStats are process-lifetime counts. Active is a point-in-time gauge.
// A command-level refusal is distinct from denying a connection or policy stop.
type ProtocolStats struct {
	Accepted, Active, Rejected, Commands, Refused         uint64
	Limited, Malformed, TimedOut, IOErrors                uint64
	Recorded, Queued, RecordErrors                        uint64
	Negotiations, Help, Status, List, Show, Version, Quit uint64
	Phase, Next, Prev, Boundary                           uint64
}

// Report exposes only locally bounded classifications. Never include user
// input, peer addresses, template identifiers, or file locations.
func (s *Server) Report() map[string]any {
	if len(s.bound) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	report := map[string]any{"listeners": s.statsLocked()}
	if s.smtpTLS != nil {
		report["smtp_starttls"] = s.smtpUpgrades
	}
	if s.status.Schema != "" {
		report["status_template"] = s.status.summary
	}
	return report
}

func (s *Server) Stats() map[string]ProtocolStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.statsLocked()
}

func (s *Server) statsLocked() map[string]ProtocolStats {
	snapshot := make(map[string]ProtocolStats, len(s.stats))
	for k, counters := range s.stats {
		snapshot[k] = *counters
	}
	return snapshot
}

// Bind names host:port for each lure. An empty address disables that protocol.
// Port 0 is allowed and lets the kernel assign an ephemeral port.
type Bind struct {
	Redis, FTP, MySQL, SMTP, Telnet, Status string
}

func Listen(runtime *sensor.Runtime) (*Server, error) {
	return ListenHost(runtime, "127.0.0.1")
}

// ListenHost uses the same explicit host as the parent sensor. Never silently
// widen an empty host to a wildcard.
func ListenHost(runtime *sensor.Runtime, host string) (*Server, error) {
	return ListenHostTLS(runtime, host, nil)
}

// ListenHostTLS accepts only the sensor's already verified in-memory server
// certificate. HTTPS does not implicitly enable STARTTLS on a separate port.
func ListenHostTLS(runtime *sensor.Runtime, host string, certificate *tls.Certificate) (*Server, error) {
	if runtime == nil || host == "" {
		return nil, errors.New("lure runtime and host are required")
	}
	address := func(port int) string {
		if port == 0 {
			return ""
		}
		return net.JoinHostPort(host, strconv.Itoa(port))
	}
	cfg := runtime.Config
	return open(runtime, Bind{
		Redis: address(cfg.RedisPort), FTP: address(cfg.FTPPort),
		MySQL: address(cfg.MySQLPort), SMTP: address(cfg.SMTPPort),
		Telnet: address(cfg.TelnetPort), Status: address(cfg.StatusPort),
	}, certificate)
}

func Open(runtime *sensor.Runtime, bind Bind) (*Server, error) {
	return open(runtime, bind, nil)
}

func open(runtime *sensor.Runtime, bind Bind, certificate *tls.Certificate) (*Server, error) {
	if runtime == nil {
		return nil, errors.New("lure runtime is required")
	}
	if catalogErr != nil && (bind.MySQL != "" || bind.Redis != "") {
		return nil, catalogErr
	}
	s := &Server{
		Runtime: runtime, timeout: readDeadline, stop: make(chan struct{}),
		active: make(map[net.Conn]struct{}), stats: make(map[string]*ProtocolStats),
	}
	if runtime.Config.SMTPStartTLS {
		if bind.SMTP == "" || runtime.Config.ValidateSensorTLS() != nil || certificate == nil ||
			certificate.Leaf == nil || len(certificate.Certificate) == 0 || certificate.PrivateKey == nil {
			return nil, errors.New("SMTP STARTTLS requires the verified sensor certificate and SMTP listener")
		}
		s.smtpTLS = &tls.Config{
			MinVersion: tls.VersionTLS12, MaxVersion: tls.VersionTLS13,
			Certificates: []tls.Certificate{*certificate}, SessionTicketsDisabled: true,
		}
	}
	if bind.Telnet != "" || bind.Status != "" {
		var err error
		if path := runtime.Config.StatusTemplateFile; path != "" {
			s.status, err = loadStatusTemplate(path)
		} else if bind.Status != "" {
			return nil, ErrStatusTemplate
		} else {
			s.status, err = parseStatusTemplate([]byte(sampleStatus))
		}
		if err != nil {
			return nil, err
		}
	}
	for _, item := range []struct {
		kind, address string
	}{
		{"redis", bind.Redis}, {"ftp", bind.FTP}, {"mysql", bind.MySQL}, {"smtp", bind.SMTP},
		{"telnet", bind.Telnet}, {"status", bind.Status},
	} {
		if item.address == "" {
			continue
		}
		listener, err := net.Listen("tcp", item.address)
		if err != nil {
			_ = s.Close()
			return nil, fmt.Errorf("listen %s: %w", item.kind, err)
		}
		listener = runtime.Traffic.Listener(item.kind, listener)
		s.bound = append(s.bound, bound{kind: item.kind, listener: listener})
		s.stats[item.kind] = &ProtocolStats{}
	}
	return s, nil
}

func (s *Server) Addr(kind string) string {
	for _, item := range s.bound {
		if item.kind == kind {
			return item.listener.Addr().String()
		}
	}
	return ""
}

func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		close(s.stop)
		if s.cancel != nil {
			s.cancel()
		}
		for c := range s.active {
			_ = c.Close()
		}
		s.mu.Unlock()
		for _, item := range s.bound {
			if err := item.listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
				s.closeErr = errors.Join(s.closeErr, err)
			}
		}
		s.workers.Wait()
	})
	return s.closeErr
}

func (s *Server) Serve(ctx context.Context) error {
	s.mu.Lock()
	if s.cancel != nil {
		s.mu.Unlock()
		return errors.New("lure server already served")
	}
	select {
	case <-s.stop:
		s.mu.Unlock()
		return s.Close()
	default:
	}
	runCtx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	failed := make(chan error, len(s.bound))
	for _, item := range s.bound {
		s.workers.Go(func() {
			if err := s.accept(runCtx, item); err != nil {
				failed <- fmt.Errorf("accept %s: %w", item.kind, err)
			}
		})
	}
	s.mu.Unlock()
	defer cancel()
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	report := func() {
		if len(s.bound) > 0 {
			slog.Info("lure_stats", "component", "sensor", "protocols", s.Stats())
		}
	}
	defer report()
	for {
		select {
		case <-ticker.C:
			report()
		case err := <-failed:
			return errors.Join(err, s.Close())
		case <-runCtx.Done():
			return s.Close()
		}
	}
}

func (s *Server) accept(ctx context.Context, item bound) error {
	for {
		conn, err := item.listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		s.mu.Lock()
		if ctx.Err() != nil {
			s.mu.Unlock()
			_ = conn.Close()
			return nil
		}
		stats := s.stats[item.kind]
		stats.Accepted++
		if len(s.active) >= maxConn {
			stats.Rejected++
			s.Runtime.Traffic.Reject(item.kind)
			s.mu.Unlock()
			_ = conn.Close()
			s.Runtime.Increment("rejected")
			continue
		}
		// Reserve capacity before starting any handler or sending a banner.
		s.active[conn] = struct{}{}
		stats.Active++
		s.workers.Go(func() {
			defer func() {
				_ = conn.Close()
				s.mu.Lock()
				delete(s.active, conn)
				stats.Active--
				s.mu.Unlock()
			}()
			s.handle(ctx, item.kind, conn)
		})
		s.mu.Unlock()
	}
}
