package control

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestWorkspaceBundleAndFallback(t *testing.T) {
	server := new(Server)
	fetch := func(path string) []byte {
		w := httptest.NewRecorder()
		server.index(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 {
			t.Fatal(path, w.Code)
		}
		return w.Body.Bytes()
	}
	raw, err := assets.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, fetch("/?assets=individual")) {
		t.Fatal("individual asset rollback changed")
	}
	served := fetch("/")
	generated := consoleBundles()
	if len(generated.files) < 2 || !bytes.Equal(served, generated.index) || bytes.Equal(raw, served) {
		t.Fatal("missing optimized index")
	}
	for _, boundary := range []string{"workflow-timeline.js", "workspace.js", "language.js", "en.js", "fact-benchmark.js", "fact-review.js", "external-observations.js", "intelligence.js", "queue-review.js"} {
		if bytes.Count(served, []byte("/assets/"+boundary+`"`)) != 1 {
			t.Fatal("deferred or optional module lost", boundary)
		}
	}
	handler := uiHandler()
	for name, asset := range generated.files {
		if !bytes.Contains(served, []byte("/assets/"+name)) {
			t.Fatal("orphan", name)
		}
		for _, marker := range []string{"/* fact-benchmark.js */", "/* intelligence.js */", "/* queue-review.js */"} {
			if bytes.Contains(asset, []byte(marker)) {
				t.Fatal("lazy script joined", marker)
			}
		}
		req := httptest.NewRequest("GET", "/"+name, nil)
		req.Header.Set("Accept-Encoding", "gzip")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != 200 || res.Header().Get("Content-Encoding") != "gzip" {
			t.Fatal(name, res.Code, res.Header())
		}
		decoded, err := gzip.NewReader(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		result, err := io.ReadAll(decoded)
		if err != nil || !bytes.Equal(result, asset) {
			t.Fatal(name, "bad compressed content", err)
		}
		if err = decoded.Close(); err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Range", "bytes=3-26")
		res = httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != http.StatusPartialContent || !bytes.Equal(res.Body.Bytes(), asset[3:27]) || res.Header().Get("Content-Encoding") != "" {
			t.Fatal(name, "bad partial", res.Code)
		}
	}
}

func TestWorkspaceBundleExplicitBoundaries(t *testing.T) {
	const page = `<head>
  <script src="/assets/a.js" defer></script>
  <script src="/assets/b.js" defer></script>
  <template>
  <script src="/assets/not-loaded.js" defer></script>
  </template>
  <script src="/assets/c.js" async></script>
  <script src="/assets/d.js" type="module"></script>
 </head><body>unchanged</body>`
	fixture := fstest.MapFS{
		"index.html": {Data: []byte(page)},
		"a.js":       {Data: []byte(`"use strict"; const first=1; // trailing comment`)},
		"b.js":       {Data: []byte(`"use strict"; const second=first;`)},
	}
	data := makeConsoleBundle(fixture)
	if len(data.files) != 1 || !strings.Contains(string(data.index), `<script src="/assets/not-loaded.js" defer></script>`) ||
		!strings.HasSuffix(string(data.index), "</head><body>unchanged</body>") {
		t.Fatal("wrong boundaries")
	}
	for _, v := range data.files {
		if !strings.Contains(string(v), "// trailing comment\n;\n/* b.js */") {
			t.Fatal("source order or separation changed")
		}
	}
	fixture["b.js"].Data = []byte("var sloppy=0")
	if len(makeConsoleBundle(fixture).index) != 0 {
		t.Fatal("mixed strictness")
	}
	delete(fixture, "b.js")
	if len(makeConsoleBundle(fixture).index) != 0 {
		t.Fatal("missing dependency must preserve source index")
	}
}
