package lureproto

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
)

func expectClosed(t *testing.T, conn net.Conn) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var one [1]byte
	n, err := conn.Read(one[:])
	var ne net.Error
	if n != 0 || err == nil || (errors.As(err, &ne) && ne.Timeout()) {
		t.Fatalf("expected prompt close, n=%d err=%v", n, err)
	}
}

func TestCloseDrainsIdleConnectionsAndCapsConcurrency(t *testing.T) {
	runtime, _ := lureRuntime(t)
	s, done := startLures(t, runtime)
	for range maxConn {
		conn := dial(t, s.Addr("ftp"))
		defer conn.Close()
		if got := readConnLine(t, conn); !strings.HasPrefix(got, "220 ") {
			t.Fatal(got)
		}
	}
	extra := dial(t, s.Addr("smtp"))
	defer extra.Close()
	expectClosed(t, extra)
	stats := s.Stats()
	if stats["ftp"].Active != maxConn || stats["smtp"].Rejected != 1 {
		t.Fatal(stats)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not stop Serve")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if p := s.Stats()["ftp"]; p.Active != 0 || p.IOErrors != 0 {
		t.Fatal(p)
	}
	if err := s.Serve(t.Context()); err == nil {
		t.Fatal("server cannot restart")
	}
}

func TestCommandBudgetAndMalformedFrame(t *testing.T) {
	runtime, _ := lureRuntime(t)
	s, done := startLures(t, runtime)
	for _, tc := range []struct{ input, output string }{
		{strings.Repeat("PING\r\n", maxCommands), strings.Repeat("+PONG\r\n", maxCommands)},
		{strings.Repeat("x", maxLine), "-ERR invalid request frame\r\n"},
	} {
		conn := dial(t, s.Addr("redis"))
		defer conn.Close()
		send(t, conn, tc.input)
		expectBytes(t, conn, tc.output)
		expectClosed(t, conn)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	<-done
	if p := s.Stats()["redis"]; p.Limited != 1 || p.Commands != maxCommands || p.Malformed != 1 {
		t.Fatal(p)
	}
}

func TestPauseDuringConnectionAndBeforeBanner(t *testing.T) {
	runtime, db := lureRuntime(t)
	s, _ := startLures(t, runtime)
	open := dial(t, s.Addr("ftp"))
	defer open.Close()
	if got := readConnLine(t, open); !strings.HasPrefix(got, "220 ") {
		t.Fatal(got)
	}
	if _, _, err := db.ChangePolicy(t.Context(), model.PolicyChange{ExpectedVersion: 2, Mode: "paused", TTLSeconds: 900}, ""); err != nil {
		t.Fatal(err)
	}
	if err := runtime.Synchronize(t.Context()); err != nil {
		t.Fatal(err)
	}
	send(t, open, "NOOP\r\n")
	expectClosed(t, open)
	for _, kind := range []string{"ftp", "mysql", "smtp"} {
		conn := dial(t, s.Addr(kind))
		defer conn.Close()
		expectClosed(t, conn)
	}
	if got := runtime.MetricsSnapshot().Rejected; got != 4 {
		t.Fatal(got)
	}
}

func TestFTPIncompleteControlFramesAndPause(t *testing.T) {
	runtime, db := lureRuntime(t)
	s, _ := startLures(t, runtime)
	for _, input := range [][]byte{{telnetIAC}, {telnetIAC, telnetWILL}} {
		conn := dial(t, s.Addr("ftp"))
		defer conn.Close()
		if got := readConnLine(t, conn); !strings.HasPrefix(got, "220 ") {
			t.Fatal(got)
		}
		send(t, conn, string(input))
		if err := conn.(*net.TCPConn).CloseWrite(); err != nil {
			t.Fatal(err)
		}
		expectClosed(t, conn)
	}
	unsupported := dial(t, s.Addr("ftp"))
	defer unsupported.Close()
	if got := readConnLine(t, unsupported); !strings.HasPrefix(got, "220 ") {
		t.Fatal(got)
	}
	send(t, unsupported, string([]byte{telnetIAC, telnetSB}))
	expectBytes(t, unsupported, "500 Invalid command line.\r\n")
	expectClosed(t, unsupported)

	paused := dial(t, s.Addr("ftp"))
	defer paused.Close()
	if got := readConnLine(t, paused); !strings.HasPrefix(got, "220 ") {
		t.Fatal(got)
	}
	send(t, paused, string([]byte{telnetIAC, telnetWILL}))
	if _, _, err := db.ChangePolicy(t.Context(), model.PolicyChange{ExpectedVersion: 2, Mode: "paused", TTLSeconds: 900}, ""); err != nil {
		t.Fatal(err)
	}
	if err := runtime.Synchronize(t.Context()); err != nil {
		t.Fatal(err)
	}
	// The connection may already be closed by the policy check, or the
	// final byte may arrive before the parser performs its second check.
	_, _ = paused.Write([]byte{1})
	expectClosed(t, paused)
	if p := s.Stats()["ftp"]; p.Malformed != 3 || p.Rejected != 1 || p.Commands != 0 || p.Recorded+p.Queued+p.RecordErrors != 0 {
		t.Fatal("control-frame accounting or policy enforcement", p)
	}
}

func TestTimeoutAndListenerFailure(t *testing.T) {
	runtime, _ := lureRuntime(t)
	s, err := Open(runtime, Bind{Redis: "127.0.0.1:0", FTP: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	s.timeout = 100 * time.Millisecond
	defer s.Close()
	done := make(chan error, 1)
	go func() { done <- s.Serve(t.Context()) }()
	conn := dial(t, s.Addr("redis"))
	defer conn.Close()
	expectClosed(t, conn)
	if err = s.bound[0].listener.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err = <-done:
		if err == nil || !strings.Contains(err.Error(), "accept redis") {
			t.Fatalf("accept failure lost: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("listener failure did not terminate Serve")
	}
	if p := s.Stats()["redis"]; p.TimedOut != 1 || p.Active != 0 {
		t.Fatal(p)
	}
}

func TestBindLoopbackAndRollback(t *testing.T) {
	runtime, _ := lureRuntime(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_, port, _ := net.SplitHostPort(addr)
	runtime.Config.RedisPort, _ = strconv.Atoi(port)
	_ = l.Close()
	if failed, err := Open(runtime, Bind{Redis: addr, SMTP: addr}); err == nil {
		_ = failed.Close()
		t.Fatal("expected bind conflict")
	}
	s, err := Listen(runtime)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.Addr("redis") != addr || s.Addr("ftp") != "" {
		t.Fatalf("unexpected bindings: %s %s", s.Addr("redis"), s.Addr("ftp"))
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err = s.Serve(ctx); err != nil {
		t.Fatal(err)
	}
}
