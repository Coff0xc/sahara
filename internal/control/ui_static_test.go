package control

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestWorkspaceAssetsGzip(t *testing.T) {
	handler := uiHandler()
	for _, name := range []string{"app.js", "workspace-entry.js", "workspace-entry.css", "fact-benchmark.js", "en.js"} {
		t.Run(name, func(t *testing.T) {
			expected, err := assets.ReadFile("web/" + name)
			if err != nil {
				t.Fatal(err)
			}
			for _, sample := range []struct {
				encoding string
				gzip     bool
			}{
				{"", false}, {"identity", false}, {"gzip", true}, {"br, gzip, deflate", true},
				{"GZIP; Q=0.6", true}, {"*;q=0.5, gzip;q=0", false}, {"gzip;q=0.25, identity;q=0.8", false},
				{"gzip;q=bad", false},
			} {
				req := httptest.NewRequest(http.MethodGet, "/"+name, nil)
				req.Header.Set("Accept-Encoding", sample.encoding)
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, req)
				if w.Code != 200 || !slices.Contains(w.Header().Values("Vary"), "Accept-Encoding") ||
					(w.Header().Get("Content-Encoding") == "gzip") != sample.gzip ||
					w.Header().Get("Content-Length") != strconv.Itoa(w.Body.Len()) {
					t.Fatal(sample, w.Code, w.Header(), w.Body.Len())
				}
				raw := w.Body.Bytes()
				if sample.gzip {
					if len(raw) >= len(expected) {
						t.Fatal("oversized transfer")
					}
					stream, err := gzip.NewReader(bytes.NewReader(raw))
					if err != nil {
						t.Fatal(err)
					}
					raw, err = io.ReadAll(stream)
					if err != nil {
						t.Fatal(err)
					}
					if err = stream.Close(); err != nil {
						t.Fatal(err)
					}
				}
				if !bytes.Equal(raw, expected) {
					t.Fatal("asset differs after decoding")
				}
			}
		})
	}
	for _, name := range []string{"app.js", "index.html", "sahara.jpg", "missing.js"} {
		req := httptest.NewRequest(http.MethodGet, "/"+name, nil)
		req.Header.Set("Accept-Encoding", "gzip")
		if name == "app.js" {
			req.Header.Set("Range", "bytes=0-12")
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Header().Get("Content-Encoding") != "" || (name == "app.js" && (w.Code != 206 || w.Body.Len() != 13)) ||
			(strings.HasPrefix(name, "missing") && w.Code != 404) {
			t.Fatal(name, w.Code, w.Header())
		}
	}
	req := httptest.NewRequest(http.MethodHead, "/app.js", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != 200 || w.Header().Get("Content-Encoding") != "gzip" || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Header())
	}
}
