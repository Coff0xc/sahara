package lureproto

import (
	"bytes"
	"context"
	"crypto/sha256"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Opt-in only. Offline module resolution keeps the client check local, even
// on a machine missing the optional, separately pinned client dependencies.
func TestLowInteractionClients(t *testing.T) {
	if pin := os.Getenv("SAHARA_CLIENTCHECK_SHA256"); pin != "" {
		t.Logf("sahara-client-v1 pin-check=%x target=%s/%s go=%s", sha256.Sum256([]byte(pin)), runtime.GOOS, runtime.GOARCH, runtime.Version())
	}
	if os.Getenv("SAHARA_TEST_LURE_CLIENTS") != "1" {
		t.Skip("set SAHARA_TEST_LURE_CLIENTS=1 to run optional driver tests")
	}
	runtime, _ := lureRuntime(t)
	ctx, cancel := context.WithCancel(t.Context())
	done := runtime.Start(ctx)
	t.Cleanup(func() { cancel(); <-done })
	s, _ := startLures(t, runtime)
	t.Run("RedisAndMySQL", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "go", "run", "-mod=readonly", ".", s.Addr("redis"), s.Addr("mysql"))
		cmd.Dir = "testdata/clientcheck"
		cmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off", "GOTOOLCHAIN=local")
		out, err := cmd.Output()
		if err != nil || !regexp.MustCompile(`^go-redis/v9 v[0-9.]{5,20} go-sql-driver/mysql v[0-9.]{5,20}$`).MatchString(strings.TrimSpace(string(out))) {
			t.Fatal("local Redis and MySQL checks did not provide driver versions")
		}
		t.Log(strings.TrimSpace(string(out)))
	})
	t.Run("FTPAndSMTP", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		python := "python"
		if _, err := exec.LookPath(python); err != nil {
			python = "python3"
		}
		secure := startSMTPFixture(t, readDeadline)
		cmd := exec.CommandContext(ctx, python, "-I", "-S", "-B", "testdata/clients.py", s.Addr("ftp"), s.Addr("smtp"), secure.Addr("smtp"))
		cmd.Stdin = bytes.NewReader(secure.rootPEM)
		standardClientVersion(t, cmd)
		p, u := secure.totals(t)
		if p.Accepted != 1 || p.Commands != 7 || p.Refused != 0 || u.Started != 1 || u.Failed != 0 {
			t.Fatal("unexpected Python SMTP TLS control dialogue")
		}
	})
}

func standardClientVersion(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	out, err := cmd.Output()
	if err != nil || !regexp.MustCompile(`^Python stdlib [0-9.]{5,20}$`).MatchString(strings.TrimSpace(string(out))) {
		t.Fatal("local standard library checks did not provide a Python version")
	}
	t.Log(strings.TrimSpace(string(out)))
}
