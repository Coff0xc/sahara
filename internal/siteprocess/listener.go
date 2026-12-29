// Package siteprocess attaches local supervised-site lifecycle checks to
// ordinary service listeners. Deployments without hooks are unaffected.
package siteprocess

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
)

type bindKey struct{}
type guardKey struct{}

func WithBinding(ctx context.Context, bound func() (func(), error)) context.Context {
	return context.WithValue(ctx, bindKey{}, bound)
}

// Bind acquires the role's ownership lock only after the kernel has granted
// the socket. Release ownership before the port is available for reuse.
func Bind(ctx context.Context, l net.Listener) (net.Listener, error) {
	acquire, ok := ctx.Value(bindKey{}).(func() (func(), error))
	if !ok {
		return l, nil
	}
	release, err := acquire()
	if err != nil {
		_ = l.Close()
		return nil, err
	}
	return &listener{Listener: l, release: release}, nil
}

type listener struct {
	net.Listener
	once    sync.Once
	release func()
}

func (l *listener) Close() error {
	l.once.Do(l.release)
	return l.Listener.Close()
}

func WithControlGuard(ctx context.Context, guard func() bool) context.Context {
	return context.WithValue(ctx, guardKey{}, guard)
}

// GuardClient applies only to the supervised collector's fresh transport,
// before its first request. A replacement endpoint must not receive a token.
func GuardClient(ctx context.Context, client *http.Client) error {
	guard, ok := ctx.Value(guardKey{}).(func() bool)
	if !ok {
		return nil
	}
	transport, ok := client.Transport.(*http.Transport)
	// The legacy TLS hook remains honored by net/http and must be rejected as well.
	//lint:ignore SA1019 reject the deprecated hook so the supervised guard cannot be bypassed
	if !ok || transport.DialTLSContext != nil || transport.DialTLS != nil {
		return errors.New("unsupported supervised control transport")
	}
	dial := transport.DialContext
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := dial(ctx, network, address)
		if err != nil {
			return nil, err
		}
		if !guard() {
			_ = conn.Close()
			return nil, errors.New("local control listener unavailable")
		}
		return conn, nil
	}
	return nil
}
