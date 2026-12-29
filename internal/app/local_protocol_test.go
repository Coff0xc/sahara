package app

import (
	"bytes"
	"context"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/localproto"
)

func TestLocalProtocolCLI(t *testing.T) {
	for _, role := range []string{"local-dns", "local-postgres", "local-modbus", "local-mqtt"} {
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
						switch role {
						case "local-modbus":
							checkLocalCLIReply(t, conn, []byte{0, 1, 0, 0, 0, 6, 1, 4, 0, 0, 0, 1}, []byte{0, 1, 0, 0, 0, 5, 1, 4, 2, 0, 236})
						case "local-mqtt":
							checkLocalCLIReply(t, conn, []byte("\x10\x10\x00\x04MQTT\x04\x02\x00\x3c\x00\x04demo"), []byte{0x20, 2, 0, 0})
						}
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

func checkLocalCLIReply(t *testing.T, conn net.Conn, request, want []byte) {
	t.Helper()
	if err := conn.SetDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write(request); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(want))
	if _, err := io.ReadFull(conn, got); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("unexpected local protocol response %x, want %x, err %v", got, want, err)
	}
}

func TestIndustrialCLIRejectsNetworkOptions(t *testing.T) {
	for _, role := range []string{"local-modbus", "local-mqtt"} {
		for _, opts := range [][]string{{"--host", "127.0.0.1"}, {"--port", "0"}, {"--port", "65536"}, {"unexpected"}} {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			err := Run(ctx, append([]string{"serve", role}, opts...), io.Discard, io.Discard)
			cancel()
			if err == nil {
				t.Fatalf("unexpectedly accepted %s %v", role, opts)
			}
		}
	}
}
