package sensor

import (
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/swarm"
)

func TestFulfillmentBrowserPage(t *testing.T) {
	v := newSensorFixture(t, false, 120).runtime
	v.swarm.apply(&swarm.Program{Generation: 1, Revision: 1, Services: []string{
		"fulfillment-orders", "fulfillment-reservations",
	}}, v.now())
	for _, path := range []string{"/fulfillment/v1/orders", "/fulfillment/v1/reservations"} {
		w := performRequest(v, "GET", path, nil, "192.0.2.3:1234", map[string]string{
			"Accept": "text/html,application/xhtml+xml,*/*;q=0.8",
		})
		page, policy := w.Body.String(), w.Header().Get("Content-Security-Policy")
		if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") ||
			!strings.Contains(page, "虚构业务") || !strings.Contains(page, "隔离模拟") ||
			!strings.Contains(policy, "default-src 'none'") || !strings.Contains(policy, "connect-src 'self'") ||
			!strings.Contains(policy, "frame-ancestors 'none'") || strings.Contains(policy, "unsafe-") {
			t.Fatalf("unexpected browser response for %s", path)
		}
		for _, tag := range []string{"style", "script"} {
			_, rest, _ := strings.Cut(page, "<"+tag+">")
			content, _, found := strings.Cut(rest, "</"+tag+">")
			sum := sha256.Sum256([]byte(strings.ReplaceAll(content, "\r\n", "\n")))
			if !found || content == "" || !strings.Contains(policy, tag+"-src 'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'") {
				t.Fatalf("%s does not match CSP on %s", tag, path)
			}
		}
	}
}
