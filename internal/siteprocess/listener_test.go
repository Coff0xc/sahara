package siteprocess

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestLocalListenerReleaseAndFailedBinding(t *testing.T) {
	for _, fail := range []bool{false, true} {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := l.Addr().String()
		released := 0
		ctx := WithBinding(t.Context(), func() (func(), error) {
			if fail {
				return nil, errors.New("synthetic lock failure")
			}
			return func() { released++ }, nil
		})
		managed, err := Bind(ctx, l)
		if (err != nil) != fail {
			t.Fatal(err)
		}
		if !fail {
			_ = managed.Close()
			_ = managed.Close()
			if released != 1 {
				t.Fatal("role lock not released exactly once")
			}
		}
		again, err := net.Listen("tcp4", addr)
		if err != nil {
			t.Fatal("listener leaked", err)
		}
		_ = again.Close()
	}
}

func TestSupervisedTransportRejectsReplacementEndpointBeforeSending(t *testing.T) {
	var requests atomic.Int64
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = io.WriteString(w, "unexpected")
	}))
	defer other.Close()
	var bound atomic.Bool
	bound.Store(true)
	guard := WithControlGuard(t.Context(), func() bool { return bound.Load() })
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
		bound.Store(false)
		return conn, err
	}}}
	if err := GuardClient(guard, client); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, other.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "synthetic")
	if res, err := client.Do(req); err == nil {
		res.Body.Close()
		t.Fatal("replacement endpoint accepted")
	}
	other.Close()
	if requests.Load() != 0 {
		t.Fatal("authenticated request reached an unowned endpoint")
	}
}

func TestSupervisedTransportRejectsCustomTLSHooks(t *testing.T) {
	guard := WithControlGuard(t.Context(), func() bool { return true })
	contextDial := func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("unexpected fixture dial")
	}
	legacyDial := func(string, string) (net.Conn, error) {
		return nil, errors.New("unexpected fixture dial")
	}
	legacy := &http.Transport{}
	//lint:ignore SA1019 exercise rejection of the legacy hook used by older callers
	legacy.DialTLS = legacyDial
	for _, transport := range []*http.Transport{legacy, {DialTLSContext: contextDial}} {
		if err := GuardClient(guard, &http.Client{Transport: transport}); err == nil {
			t.Fatal("custom TLS dial hook accepted in a supervised transport")
		}
	}
}
