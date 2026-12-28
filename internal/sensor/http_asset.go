package sensor

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/narrative"
)

// Stage only generated public assets in memory. This lets evidence describe
// the selected status before delivery, without writing to the client until
// the usual observation and reply checks have succeeded.
type assetReply struct {
	strings.Builder
	header http.Header
	status int
}

func (a *assetReply) Header() http.Header    { return a.header }
func (a *assetReply) WriteHeader(status int) { a.status = status }

func prepareAsset(req *http.Request, match narrative.Match) *assetReply {
	if (req.Method != http.MethodGet && req.Method != http.MethodHead) || match.Status != http.StatusOK ||
		match.CacheControl != "public, max-age=300" || match.DisclosedCredentialID != "" || match.SSHCredentialID != "" {
		return nil
	}
	switch match.Stage {
	case "l1_css", "l1_js", "l1_sourcemap":
	default:
		return nil
	}
	return prepareStaticRepresentation(req, match.Body, match.ContentType, match.CacheControl)
}

// prepareStaticRepresentation also serves bounded, synthetic local fixtures.
// It has no filesystem access and does not forward arbitrary request headers.
func prepareStaticRepresentation(req *http.Request, body, contentType, cacheControl string) *assetReply {
	sum := sha256.Sum256([]byte(body))
	reply := &assetReply{header: make(http.Header)}
	reply.header.Set("Content-Type", contentType)
	reply.header.Set("Cache-Control", cacheControl)
	reply.header.Set("ETag", `"`+hex.EncodeToString(sum[:])+`"`)
	// Do not carry user identifiers into the asset selector. A single byte
	// range keeps the staged payload bounded by one full representation.
	selected := &http.Request{Method: req.Method, Header: make(http.Header)}
	for _, name := range []string{"If-Match", "If-None-Match"} {
		if values := req.Header.Values(name); len(values) > 0 {
			selected.Header.Set(name, strings.Join(values, ","))
		}
	}
	if ranges := req.Header.Values("Range"); req.Method == http.MethodGet && len(ranges) == 1 &&
		len(ranges[0]) <= 128 && strings.HasPrefix(ranges[0], "bytes=") && !strings.Contains(ranges[0], ",") {
		selected.Header.Set("Range", ranges[0])
		selected.Header.Set("If-Range", req.Header.Get("If-Range"))
	}
	http.ServeContent(reply, selected, "", time.Time{}, strings.NewReader(body))
	if reply.status >= 400 {
		reply.header.Set("Cache-Control", "no-store")
		reply.header.Del("ETag")
	}
	return reply
}

func (a *assetReply) send(w http.ResponseWriter) error {
	for name, values := range a.header {
		w.Header()[name] = values
	}
	w.WriteHeader(a.status)
	if a.Len() == 0 {
		return nil
	}
	_, err := io.WriteString(w, a.String())
	return err
}
