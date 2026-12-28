package app

import (
	"context"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/localproto"
)

func TestLocalProtocolCLI(t *testing.T) {
	for _, role := range []string{"local-dns", "local-postgres"} {
		t.Run(role, func(t *testing.T) {
			var port int
			if role == "local-dns" {
				candidate, err := localproto.OpenDNS(0)
				if err != nil {
					t.Fatal(err)
				}
				port = candidate.LocalAddr().(*net.UDPAddr).Port
				_ = candidate.Close()
			} else {
				candidate, err := localproto.OpenPostgres(0)
				if err != nil {
					t.Fatal(err)
				}
				port = candidate.Addr().(*net.TCPAddr).Port
				_ = candidate.Close()
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() {
				done <- Run(ctx, []string{"serve", role, "--port", strconv.Itoa(port)}, io.Discard, io.Discard)
			}()
			address := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
			for {
				attempt, stop := context.WithTimeout(ctx, 200*time.Millisecond)
				var reachable bool
				if role == "local-dns" {
					resolver := net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
						return (&net.Dialer{}).DialContext(ctx, network, address)
					}}
					ips, err := resolver.LookupIP(attempt, "ip4", localproto.DNSName)
					reachable = err == nil && len(ips) == 1 && ips[0].String() == "192.0.2.10"
				} else {
					conn, err := (&net.Dialer{}).DialContext(attempt, "tcp4", address)
					if err == nil {
						_ = conn.Close()
						reachable = true
					}
				}
				stop()
				if reachable {
					break
				}
				if ctx.Err() != nil {
					t.Fatal("CLI never started local fixture")
				}
				time.Sleep(20 * time.Millisecond)
			}
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("CLI did not stop local fixture")
			}
		})
	}
}
