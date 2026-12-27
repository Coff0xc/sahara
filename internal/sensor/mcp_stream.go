package sensor

import (
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

var mcpQuality = regexp.MustCompile(`^(0(\.[0-9]{0,3})?|1(\.0{0,3})?)$`)

// Both media types are mandatory for Streamable HTTP POST. Use JSON on a
// tie to preserve the existing default and avoid unnecessary open streams.
func negotiateMCP(raw string) (preferSSE, acceptable bool) {
	jsonQ, sseQ := mcpQualityValues(raw)
	return sseQ > jsonQ, jsonQ > 0 && sseQ > 0
}

func mcpQualityValues(raw string) (jsonQ, sseQ float64) {
	if len(raw) > 4096 {
		return 0, 0
	}
	for part := range strings.SplitSeq(raw, ",") {
		media, params, err := mime.ParseMediaType(strings.TrimSpace(part))
		if err != nil {
			return 0, 0
		}
		quality := 1.0
		if q, ok := params["q"]; ok {
			if !mcpQuality.MatchString(q) {
				return 0, 0
			}
			quality, _ = strconv.ParseFloat(q, 64)
		}
		switch media {
		case "application/json":
			jsonQ = max(jsonQ, quality)
		case "text/event-stream":
			sseQ = max(sseQ, quality)
		}
	}
	return jsonQ, sseQ
}

// One POST, at most one requested progress notification, one terminal RPC
// response, then EOF. No event IDs: this transport never replays responses.
func (value *Runtime) writeMCPStream(w http.ResponseWriter, r *http.Request, read *mcpRead, peerRef string, result rpcResult, progress any) {
	if !value.readReady(read, w, r, false) {
		return
	}
	controller := http.NewResponseController(w)
	if deadline, ok := read.ctx.Deadline(); ok {
		if err := controller.SetWriteDeadline(deadline); err != nil && !errors.Is(err, http.ErrNotSupported) {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
	}
	m := &read.sessions.metrics
	m.streams.Add(1)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	write := func(data any, final bool) bool {
		raw, err := json.Marshal(data)
		if err != nil || r.Context().Err() != nil || value.Paused() || value.BlockedRef(peerRef) ||
			read.checkpoint(value.now().Unix(), final) != nil {
			return false
		}
		frame := append([]byte("event: message\ndata: "), raw...)
		frame = append(frame, '\n', '\n')
		if n, err := w.Write(frame); err != nil || n != len(frame) || r.Context().Err() != nil || read.ctx.Err() != nil {
			return false
		}
		return controller.Flush() == nil && r.Context().Err() == nil && read.ctx.Err() == nil
	}
	interrupted := func() {
		m.interrupted.Add(1)
		if errors.Is(read.ctx.Err(), context.DeadlineExceeded) {
			m.timeout.Add(1)
		} else if r.Context().Err() != nil {
			m.disconnected.Add(1)
		}
	}
	if progress != nil {
		update := map[string]any{
			"jsonrpc": "2.0", "method": "notifications/progress",
			"params": map[string]any{"progressToken": progress, "progress": 1, "total": 1, "message": "Review ready"},
		}
		if !write(update, false) {
			interrupted()
			return
		}
		m.progress.Add(1)
	}
	if !write(result, true) {
		interrupted()
		return
	}
	m.completed.Add(1)
}
