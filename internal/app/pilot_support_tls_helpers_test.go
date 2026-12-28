package app

import (
	"bytes"
	"io"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Exercise the public setup path with its own ephemeral loopback ports and
// private test directory. Do not install either CA in the system trust store.
func supportHTTPSFixture(t *testing.T) (string, localSite) {
	t.Helper()
	for _, name := range []string{"TRAP_AIDECOY_DATABASE", "TRAP_AIDECOY_GATEWAY", "TRAP_AIDECOY_EVIDENCE_KEY"} {
		t.Setenv(name, "")
	}
	root := filepath.Join(testPrivateParent(t), "hidden-marker")
	args := []string{"setup", "--site", root, "--sensor-https", "--node-id", "offline-1", "--json"}
	for _, flag := range []string{"--control-port", "--http-port", "--ssh-port"} {
		l := wizardPort(t)
		defer l.Close()
		args = append(args, flag, strconv.Itoa(l.Addr().(*net.TCPAddr).Port))
	}
	if err := Run(t.Context(), args, io.Discard, io.Discard); err != nil {
		t.Fatal("cannot prepare synthetic HTTPS site", err)
	}
	site, err := readLocalSite(root)
	if err != nil {
		t.Fatal("cannot read synthetic HTTPS site")
	}
	return root, site
}

func supportNoHTTPSSecrets(t *testing.T, root string, texts ...string) {
	t.Helper()
	joined := strings.Join(texts, "\n")
	hidden := []string{root, "hidden-marker", "offline-1", "127.0.0.1", ".pem", "TRAP_", ".env", "PRIVATE KEY", "CERTIFICATE", "Sahara local sensor"}
	for _, base := range []string{"sensor-ca.pem", "sensor-key.pem", "sensor-cert.pem"} {
		raw := updateRead(t, filepath.Join(root, "sensor", base))
		for _, line := range bytes.Split(raw, []byte("\n")) {
			if len(line) >= 32 {
				hidden = append(hidden, string(line))
			}
		}
	}
	for _, secret := range hidden {
		if strings.Contains(joined, secret) {
			t.Fatal("support report disclosed a private detail")
		}
	}
}
