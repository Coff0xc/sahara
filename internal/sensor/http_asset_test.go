package sensor

import (
	"crypto/sha256"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/narrative"
)

func publicAssetFixture(t *testing.T, limit int) (*sensorFixture, *narrative.Pack) {
	t.Helper()
	fixture := newSensorFixture(t, false, limit)
	fixture.runtime.Config.NarrativeProfile = narrative.ProfileOpsPortal
	if err := fixture.runtime.SetScenarioBundle(nil, ""); err != nil {
		t.Fatal(err)
	}
	pack := fixture.runtime.ActiveNarrative()
	if pack == nil {
		t.Fatal("public narrative assets unavailable")
	}
	return fixture, pack
}

func TestHTTPPublicAssetsETagAndSingleRanges(t *testing.T) {
	if pin := os.Getenv("SAHARA_CLIENTCHECK_SHA256"); pin != "" {
		t.Logf("sahara-client-v1 pin-check=%x target=%s/%s go=%s", sha256.Sum256([]byte(pin)), runtime.GOOS, runtime.GOARCH, runtime.Version())
	}
	t.Logf("Go net/http %s", runtime.Version())
	fixture, pack := publicAssetFixture(t, 120)
	server := httptest.NewServer(fixture.runtime.Handler())
	defer server.Close()
	var statuses []int
	send := func(method, path string, headers http.Header, want int) (http.Header, string) {
		t.Helper()
		req, err := http.NewRequest(method, server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		for key, values := range headers {
			for _, v := range values {
				req.Header.Add(key, v)
			}
		}
		res, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || res.StatusCode != want {
			t.Fatalf("%s %s: %d want %d error %v", method, path, res.StatusCode, want, err)
		}
		if res.Header.Get("X-Content-Type-Options") != "nosniff" || res.Header.Get("X-Robots-Tag") != "noindex" {
			t.Fatal("asset headers lost")
		}
		if method == "HEAD" && len(data) != 0 {
			t.Fatal("HEAD returned a body")
		}
		statuses = append(statuses, want)
		return res.Header, string(data)
	}
	seen := map[string]bool{}
	for _, path := range []string{pack.CSSPath(), pack.JSPath(), pack.SourceMapPath()} {
		header, body := send("GET", path, nil, 200)
		tag := header.Get("ETag")
		if len(tag) != 66 || seen[tag] || len(body) < 10 || header.Get("Accept-Ranges") != "bytes" ||
			header.Get("Content-Length") != strconv.Itoa(len(body)) || header.Get("Cache-Control") != "public, max-age=300" {
			t.Fatal("invalid cache metadata")
		}
		seen[tag] = true
		head, _ := send("HEAD", path, http.Header{"Range": {"bytes=0-5"}}, 200)
		if head.Get("Content-Length") != header.Get("Content-Length") || head.Get("Content-Type") != header.Get("Content-Type") || head.Get("ETag") != tag {
			t.Fatal("HEAD representation metadata differs")
		}
		cache, data := send("GET", path, http.Header{"If-None-Match": {`"opaque-test-value"`, "W/" + tag}}, 304)
		if data != "" || cache.Get("ETag") != tag || cache.Get("Cache-Control") != header.Get("Cache-Control") ||
			cache.Get("Content-Range") != "" || cache.Get("Content-Length") != "" {
			t.Fatal("invalid conditional response")
		}
		send("HEAD", path, http.Header{"If-None-Match": {"*"}}, 304)
		part, prefix := send("GET", path, http.Header{"Range": {"bytes=0-5"}, "If-Range": {tag}}, 206)
		if prefix != body[:6] || part.Get("Content-Range") != "bytes 0-5/"+strconv.Itoa(len(body)) || part.Get("Content-Length") != "6" {
			t.Fatal("incorrect partial representation")
		}
		for _, headers := range []http.Header{
			{"If-None-Match": {`"other"`}}, {"Range": {"bytes=0-2,6-8"}}, {"Range": {"bytes=0-3"}, "If-Range": {`"other"`}},
		} {
			if _, got := send("GET", path, headers, 200); got != body {
				t.Fatal("full representation expected")
			}
		}
		failed, _ := send("GET", path, http.Header{"If-Match": {"W/" + tag}}, 412)
		if failed.Get("Cache-Control") != "no-store" {
			t.Fatal("failed precondition was cacheable")
		}
		invalid, _ := send("GET", path, http.Header{"Range": {"bytes=99999999-"}}, 416)
		if invalid.Get("Content-Range") != "bytes */"+strconv.Itoa(len(body)) || invalid.Get("Cache-Control") != "no-store" {
			t.Fatal("incorrect invalid range metadata")
		}
	}
	rows, err := fixture.database.DB.Query("SELECT sealed FROM event_evidence ORDER BY rowid")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		var sealed string
		if err := rows.Scan(&sealed); err != nil {
			t.Fatal(err)
		}
		record, err := evidence.Open(fixture.runtime.Config.EvidenceKey, sealed)
		if err != nil {
			t.Fatal(err)
		}
		if count >= len(statuses) || !strings.Contains(record.Summary, "status="+strconv.Itoa(statuses[count])) || strings.Contains(record.Summary, "opaque-test-value") {
			t.Fatalf("unexpected evidence at index %d", count)
		}
		count++
	}
	if err := rows.Err(); err != nil || count != len(statuses) {
		t.Fatalf("observations %d want %d err %v", count, len(statuses), err)
	}
}

func TestHTTPAssetPreconditionsDoNotBypassAdmission(t *testing.T) {
	const peer = "192.0.2.7:20000"
	conditional := map[string]string{"If-None-Match": "*"}
	check := func(t *testing.T, r *httptest.ResponseRecorder, want int) {
		t.Helper()
		if r.Code != want || r.Header().Get("ETag") != "" || r.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("unexpected cacheable or successful response: status %d expected %d", r.Code, want)
		}
	}
	t.Run("dynamic-and-methods", func(t *testing.T) {
		f, p := publicAssetFixture(t, 120)
		check(t, performRequest(f.runtime, "GET", "/login", nil, peer, conditional), 200)
		res := performRequest(f.runtime, "POST", p.CSSPath(), nil, peer, conditional)
		check(t, res, 405)
		if res.Header().Get("Allow") != "GET, HEAD" {
			t.Fatal("lost method contract")
		}
	})
	t.Run("rate-limit", func(t *testing.T) {
		f, p := publicAssetFixture(t, 1)
		if res := performRequest(f.runtime, "GET", p.CSSPath(), nil, peer, conditional); res.Code != 304 {
			t.Fatalf("first conditional: %d", res.Code)
		}
		res := performRequest(f.runtime, "GET", p.CSSPath(), nil, peer, conditional)
		check(t, res, 429)
		if res.Header().Get("Retry-After") != "60" {
			t.Fatal("missing retry metadata")
		}
	})
	t.Run("paused", func(t *testing.T) {
		f, p := publicAssetFixture(t, 120)
		f.runtime.policy.Mode = "paused"
		check(t, performRequest(f.runtime, "GET", p.CSSPath(), nil, peer, conditional), 503)
		if f.runtime.HTTPPassiveQueued.Load() != 1 {
			t.Fatal("passive request not persisted")
		}
	})
	t.Run("disconnected", func(t *testing.T) {
		f, p := publicAssetFixture(t, 120)
		f.hub.Close()
		check(t, performRequest(f.runtime, "GET", p.CSSPath(), nil, peer, conditional), 503)
		if n, err := f.runtime.Outbox.Pending(t.Context()); err != nil || n != 1 {
			t.Fatalf("failed delivery was not queued: depth=%d error=%v", n, err)
		}
	})
}
