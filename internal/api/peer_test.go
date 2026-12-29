package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTrustedProxyPeerAndTransport(t *testing.T) {
	proxies, err := ParseTrustedProxies("127.0.0.1, 192.0.2.0/24, 2001:db8::1")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, remote, forwarded, protocol, peer string
		status                                  int
		secure, local                           bool
	}{
		{"direct", "203.0.113.8:1000", "198.51.100.7", "https", "203.0.113.8", 200, false, false},
		{"local", "127.0.0.1:1000", "", "", "127.0.0.1", 200, true, true},
		{"proxy", "127.0.0.1:1000", "198.51.100.7", "https", "198.51.100.7", 200, true, false},
		{"chain", "127.0.0.1:1000", "198.51.100.7, 203.0.113.8, 192.0.2.2", "https", "203.0.113.8", 200, true, false},
		{"plain", "127.0.0.1:1000", "198.51.100.7", "http", "198.51.100.7", 200, false, false},
		{"forwarded-loopback", "127.0.0.1:1000", "127.0.0.1", "http", "127.0.0.1", 200, false, false},
		{"ipv6", "[2001:db8::1]:1000", "2001:db8::2", "https", "2001:db8::2", 200, true, false},
		{"malformed", "127.0.0.1:1000", "invalid", "https", "", 400, false, false},
		{"missing-source", "127.0.0.1:1000", "", "https", "", 400, false, false},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			handler := proxies.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if Peer(r) != item.peer || SecureTransport(r) != item.secure || DirectLoopback(r) != item.local {
					t.Error("incorrect source or transport classification")
				}
				w.WriteHeader(http.StatusOK)
			}))
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.RemoteAddr = item.remote
			if item.forwarded != "" {
				r.Header.Set("X-Forwarded-For", item.forwarded)
			}
			if item.protocol != "" {
				r.Header.Set("X-Forwarded-Proto", item.protocol)
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != item.status {
				t.Fatalf("status %d, want %d", w.Code, item.status)
			}
		})
	}
	for _, invalid := range []string{"0.0.0.0/0", "::/0", "invalid", "127.0.0.1,", "fe80::1%eth0"} {
		if _, err := ParseTrustedProxies(invalid); err == nil {
			t.Fatal("accepted invalid trusted proxy setting")
		}
	}
}

func TestForwardedHeadersIgnoredByDefault(t *testing.T) {
	proxies, err := ParseTrustedProxies("")
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "203.0.113.8:1000"
	r.Header.Set("X-Forwarded-For", "127.0.0.1")
	r.Header.Set("X-Forwarded-Proto", "https")
	proxies.Wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if Peer(r) != "203.0.113.8" || SecureTransport(r) || DirectLoopback(r) {
			t.Fatal("untrusted forwarding metadata changed the request")
		}
	})).ServeHTTP(httptest.NewRecorder(), r)
}

func TestRequiredProxyRejectsMissingMetadata(t *testing.T) {
	proxies, required, err := ParseProxyConfiguration("192.0.2.9", "127.0.0.1", "192.0.2.8")
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct {
		remote, source, protocol string
		status                   int
	}{
		{"192.0.2.8:1000", "", "", 400},
		{"192.0.2.8:1000", "198.51.100.20", "", 400},
		{"192.0.2.8:1000", "198.51.100.20", "https", 200},
		{"192.0.2.8:1000", "198.51.100.20", "invalid", 400},
		{"127.0.0.1:1000", "", "", 200},
		{"192.0.2.9:1000", "198.51.100.20", "https", 200},
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = item.remote
		if item.source != "" {
			r.Header.Set("X-Forwarded-For", item.source)
		}
		if item.protocol != "" {
			r.Header.Set("X-Forwarded-Proto", item.protocol)
		}
		w := httptest.NewRecorder()
		proxies.WrapRequired(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if item.source != "" && (Peer(r) != item.source || !SecureTransport(r) || DirectLoopback(r)) {
				t.Error("incorrect forwarded attribution")
			}
			w.WriteHeader(http.StatusOK)
		}), required).ServeHTTP(w, r)
		if w.Code != item.status {
			t.Fatalf("proxy policy returned %d, want %d", w.Code, item.status)
		}
	}
}
