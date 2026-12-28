package localproto

import (
	"context"
	"net"
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"
)

func TestDNSNormalResolver(t *testing.T) {
	conn, err := OpenDNS(0)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- ServeDNS(ctx, conn) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	resolver := net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, conn.LocalAddr().String())
	}}
	look, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	ip, err := resolver.LookupIP(look, "ip4", DNSName)
	if err != nil || len(ip) != 1 || ip[0].String() != "192.0.2.10" {
		t.Fatal("unexpected catalog DNS response", ip, err)
	}
	if _, err := resolver.LookupIP(look, "ip4", "missing.sahara.test."); err == nil {
		t.Fatal("missing synthetic domain resolved")
	}
}

func TestPostgresNormalClient(t *testing.T) {
	if os.Getenv("SAHARA_TEST_LOCAL_POSTGRES") != "1" {
		t.Skip("set SAHARA_TEST_LOCAL_POSTGRES=1 with the pinned offline client dependency")
	}
	listener, err := OpenPostgres(0)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- ServePostgres(ctx, listener) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	check, stop := context.WithTimeout(ctx, 90*time.Second)
	defer stop()
	command := exec.CommandContext(check, "go", "run", "-mod=readonly", ".", strconv.Itoa(listener.Addr().(*net.TCPAddr).Port))
	command.Dir = "testdata/clientcheck"
	command.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off", "GOTOOLCHAIN=local")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatal("PostgreSQL fixture client", err, string(output))
	} else {
		t.Log(string(output))
	}
}
