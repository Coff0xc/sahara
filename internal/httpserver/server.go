// Package httpserver provides the bounded lifecycle used by Sahara's
// HTTP-facing processes.
package httpserver

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"time"

	"github.com/Coff0xc/sahara/internal/siteprocess"
	"github.com/Coff0xc/sahara/internal/traffic"
)

// Config controls listener and request resource limits.
type Config struct {
	Address     string
	OnListening func(bool)
	Traffic     *traffic.Meter
	TLSCert     string
	TLSKey      string
	// TLSCertificate is an immutable prevalidated pair. It replaces both
	// file names so serving never reopens material after preflight.
	TLSCertificate    *tls.Certificate
	ReadHeaderTimeout time.Duration
	ReadTimeout       time.Duration
	WriteTimeout      time.Duration
	IdleTimeout       time.Duration
	MaxHeaderBytes    int
	ShutdownTimeout   time.Duration
}

// Defaults returns conservative limits for API and decoy traffic.
func Defaults(address string) Config {
	return Config{
		Address:           address,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    32 << 10,
		ShutdownTimeout:   12 * time.Second,
	}
}

// Run serves until startup fails or ctx is canceled. TLS credentials must be
// supplied as a pair.
func Run(ctx context.Context, config Config, handler http.Handler) error {
	if handler == nil {
		return errors.New("HTTP handler is required")
	}
	if (config.TLSCert == "") != (config.TLSKey == "") {
		return errors.New("TLS certificate and key must be set together")
	}
	if pair := config.TLSCertificate; pair != nil {
		if config.TLSCert != "" || len(pair.Certificate) == 0 || len(pair.Certificate[0]) == 0 || pair.PrivateKey == nil {
			return errors.New("invalid or ambiguous in-memory TLS configuration")
		}
	}
	listener, err := net.Listen("tcp", config.Address)
	if err != nil {
		return err
	}
	listener, err = siteprocess.Bind(ctx, listener)
	if err != nil {
		return err
	}
	// ServeTLS can fail while loading credentials before Serve owns the listener.
	defer listener.Close()
	if config.Traffic != nil {
		listener = config.Traffic.Listener("http", listener)
	}
	if config.OnListening != nil {
		config.OnListening(true)
		defer config.OnListening(false)
	}
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: config.ReadHeaderTimeout,
		ReadTimeout:       config.ReadTimeout,
		WriteTimeout:      config.WriteTimeout,
		IdleTimeout:       config.IdleTimeout,
		MaxHeaderBytes:    config.MaxHeaderBytes,
		BaseContext: func(net.Listener) context.Context {
			return ctx
		},
	}
	errCh := make(chan error, 1)
	if pair := config.TLSCertificate; pair != nil {
		server.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{*pair}}
		// The default TLS handshake diagnostics include remote addresses and
		// peer-supplied content. Keep those out of the sensor's process log.
		server.ErrorLog = log.New(io.Discard, "", 0)
	}
	if config.Traffic != nil {
		server.ConnState = traffic.HTTPState
	}
	go func() {
		var serveErr error
		if config.TLSCert != "" || config.TLSCertificate != nil {
			serveErr = server.ServeTLS(listener, config.TLSCert, config.TLSKey)
		} else {
			serveErr = server.Serve(listener)
		}
		errCh <- serveErr
	}()

	select {
	case serveErr := <-errCh:
		if serveErr == nil || errors.Is(serveErr, http.ErrServerClosed) || errors.Is(serveErr, net.ErrClosed) {
			return nil
		}
		return serveErr
	case <-ctx.Done():
		timeout := config.ShutdownTimeout
		if timeout <= 0 {
			timeout = 12 * time.Second
		}
		shutdownCtx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			_ = server.Close()
			return err
		}
		return nil
	}
}
