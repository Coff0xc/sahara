package sensor

import (
	"net/http"
	"strings"

	"github.com/Coff0xc/sahara/internal/agentmark"
	"github.com/Coff0xc/sahara/internal/model"
)

// Only inspect header names for proprietary indicators. A login body
// never enters this function. Existing evidence policies are unchanged.
func markHTTP(r *http.Request, body string, signals []model.Signal, programs ...*agentmark.Program) []model.Signal {
	header := false
	for name := range r.Header {
		if strings.EqualFold(name, "X-Artx-Key") || strings.EqualFold(name, "X-Artex-Replay-Nonce") {
			header = true
			break
		}
	}
	kind, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";")
	if !strings.EqualFold(strings.TrimSpace(kind), "application/x-www-form-urlencoded") {
		body = ""
	}
	codes := agentmark.Detect(r.UserAgent(), r.URL.Path, r.URL.RawQuery, body, header)
	if len(programs) > 0 && programs[0] != nil {
		names := make([]string, 0, len(r.Header))
		for k := range r.Header {
			names = append(names, k)
		}
		codes = programs[0].Match(r.UserAgent(), r.URL.Path, r.URL.RawQuery, body, names, codes)
	}
	for _, code := range codes {
		signals = append(signals, model.Signal(code))
	}
	return signals
}
