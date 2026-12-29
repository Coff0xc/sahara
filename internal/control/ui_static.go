package control

import (
	"bytes"
	"compress/gzip"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Limit retained representations to the embedded JS and CSS bundle. This
// middleware never sees a response from an authenticated API or a template.
func compressedConsoleAssets(content fs.FS) http.Handler {
	fallback := http.FileServer(http.FS(content))
	files, err := fs.ReadDir(content, ".")
	if err != nil {
		return fallback
	}
	bundles := consoleBundles().files
	encoded := make(map[string]func() []byte)
	for name := range bundles {
		encoded[name] = sync.OnceValue(func() []byte { return compressedUI(bundles[name]) })
	}
	for _, file := range files {
		name := file.Name()
		if file.IsDir() || (!strings.HasSuffix(name, ".js") && !strings.HasSuffix(name, ".css")) {
			continue
		}
		encoded[name] = sync.OnceValue(func() []byte {
			raw, err := fs.ReadFile(content, name)
			if err != nil {
				return nil
			}
			return compressedUI(raw)
		})
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		form, exists := encoded[name]
		if exists {
			w.Header().Add("Vary", "Accept-Encoding")
			if (r.Method == http.MethodGet || r.Method == http.MethodHead) && r.Header.Get("Range") == "" && acceptConsoleGzip(r.Header.Values("Accept-Encoding")) {
				if payload := form(); len(payload) > 0 {
					typ := "text/javascript; charset=utf-8"
					if strings.HasSuffix(name, ".css") {
						typ = "text/css; charset=utf-8"
					}
					w.Header().Set("Content-Type", typ)
					w.Header().Set("Content-Encoding", "gzip")
					w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
					http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(payload))
					return
				}
			}
		}
		if raw, ok := bundles[name]; ok {
			http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(raw))
			return
		}
		fallback.ServeHTTP(w, r)
	})
}

func compressedUI(raw []byte) []byte {
	var buf bytes.Buffer
	out, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if err != nil {
		return nil
	}
	if _, err = out.Write(raw); err != nil {
		return nil
	}
	if err = out.Close(); err != nil || buf.Len() >= len(raw) {
		return nil
	}
	return buf.Bytes()
}

func acceptConsoleGzip(headers []string) bool {
	explicit, wildcard, identity := -1., -1., -1.
	for _, header := range headers {
		for _, item := range strings.Split(header, ",") {
			name, params, set := strings.Cut(item, ";")
			value := 1.
			if set {
				key, weight, ok := strings.Cut(strings.TrimSpace(params), "=")
				q, err := strconv.ParseFloat(strings.TrimSpace(weight), 64)
				if !ok || !strings.EqualFold(strings.TrimSpace(key), "q") || err != nil || !(0 <= q && q <= 1) {
					value = 0
				} else {
					value = q
				}
			}
			switch strings.ToLower(strings.TrimSpace(name)) {
			case "gzip":
				explicit = value
			case "*":
				wildcard = value
			case "identity":
				identity = value
			}
		}
	}
	if explicit < 0 {
		explicit = wildcard
	}
	return explicit > 0 && explicit >= identity
}
