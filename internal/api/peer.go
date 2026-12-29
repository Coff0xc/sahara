package api

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// TrustedProxies is opt-in. Only a configured immediate TCP peer may
// supply forwarding metadata. A zero value preserves direct-peer behavior.
type TrustedProxies []netip.Prefix

const maxProxyHops = 16

func ParseTrustedProxies(value string) (TrustedProxies, error) {
	if strings.TrimSpace(value) == "" {
		return nil, nil
	}
	entries := strings.Split(value, ",")
	if len(entries) > maxProxyHops {
		return nil, errors.New("too many trusted proxy addresses")
	}
	proxies := make(TrustedProxies, 0, len(entries))
	for _, entry := range entries {
		entry = strings.TrimSpace(entry)
		if address, err := netip.ParseAddr(entry); err == nil && address.Zone() == "" && !address.IsUnspecified() {
			address = address.Unmap()
			proxies = append(proxies, netip.PrefixFrom(address, address.BitLen()))
			continue
		}
		prefix, err := netip.ParsePrefix(entry)
		if err != nil || prefix.Bits() == 0 || prefix.Addr().Is4In6() || prefix.Masked().Addr().IsUnspecified() {
			return nil, errors.New("invalid trusted proxy address or CIDR")
		}
		proxies = append(proxies, prefix.Masked())
	}
	return proxies, nil
}

func (proxies TrustedProxies) contains(address netip.Addr) bool {
	for _, prefix := range proxies {
		if prefix.Contains(address.Unmap()) {
			return true
		}
	}
	return false
}

type forwardedPeerKey struct{}

type forwardedPeer struct {
	address string
	https   bool
}

func (proxies TrustedProxies) Wrap(next http.Handler) http.Handler {
	if len(proxies) == 0 {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		socket, err := netip.ParseAddr(transportPeer(r))
		if err != nil || !proxies.contains(socket) {
			next.ServeHTTP(w, r)
			return
		}
		values := r.Header.Values("X-Forwarded-For")
		if len(values) == 0 {
			if len(r.Header.Values("X-Forwarded-Proto")) != 0 {
				Error(w, http.StatusBadRequest, "invalid_forwarded_peer")
				return
			}
			// Direct local health checks and clients can share the listener.
			// Configured proxies must supply a sanitized X-Forwarded-For.
			next.ServeHTTP(w, r)
			return
		}
		raw := strings.Join(values, ",")
		parts := strings.Split(raw, ",")
		if len(raw) > 1024 || len(parts) > maxProxyHops {
			Error(w, http.StatusBadRequest, "invalid_forwarded_peer")
			return
		}
		chain := make([]netip.Addr, len(parts))
		for i, part := range parts {
			address, err := netip.ParseAddr(strings.TrimSpace(part))
			if err != nil || address.Zone() != "" || address.IsUnspecified() {
				Error(w, http.StatusBadRequest, "invalid_forwarded_peer")
				return
			}
			chain[i] = address.Unmap()
		}
		// Walk from the socket toward the client and stop at the first
		// untrusted hop. Earlier client-supplied entries have no authority.
		address := chain[0]
		for i := len(chain) - 1; i >= 0; i-- {
			if !proxies.contains(chain[i]) {
				address = chain[i]
				break
			}
		}
		protocol := r.Header.Values("X-Forwarded-Proto")
		peer := forwardedPeer{address: address.String(), https: len(protocol) == 1 && protocol[0] == "https"}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), forwardedPeerKey{}, peer)))
	})
}

// Peer returns the effective source address for attribution and rate limits.
func Peer(request *http.Request) string {
	if peer, ok := request.Context().Value(forwardedPeerKey{}).(forwardedPeer); ok {
		return peer.address
	}
	return transportPeer(request)
}

// DirectLoopback protects resources that require a direct local connection.
func DirectLoopback(request *http.Request) bool {
	_, forwarded := request.Context().Value(forwardedPeerKey{}).(forwardedPeer)
	return !forwarded && net.ParseIP(transportPeer(request)).IsLoopback()
}

// SecureTransport recognizes TLS termination only at an explicitly trusted
// proxy supplying validated forwarding metadata.
func SecureTransport(request *http.Request) bool {
	if request.TLS != nil {
		return true
	}
	if peer, ok := request.Context().Value(forwardedPeerKey{}).(forwardedPeer); ok {
		return peer.https
	}
	return DirectLoopback(request)
}
