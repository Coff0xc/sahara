package model

import (
	"crypto/sha256"
	"os"
	"runtime"
	"runtime/debug"
	"testing"
)

// The implicit Go build tag and the toolchain's own -race setting must
// agree. Don't infer instrumentation from the filename, CGO or GORACE.
func TestClientSuiteBuild(t *testing.T) {
	meta, ok := debug.ReadBuildInfo()
	if !ok {
		t.Fatal("test build metadata unavailable")
	}
	race := false
	for _, b := range meta.Settings {
		if b.Key == "-race" {
			race = b.Value == "true"
		}
	}
	if race != clientSuiteRace {
		t.Fatal("build constraint and test binary race setting differ")
	}
	if pin := os.Getenv("SAHARA_CLIENTCHECK_SHA256"); pin != "" {
		t.Logf("sahara-suite-v1 pin-check=%x target=%s/%s go=%s race=%t", sha256.Sum256([]byte(pin)), runtime.GOOS, runtime.GOARCH, runtime.Version(), race)
	}
}
