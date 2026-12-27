package app

import (
	"context"
	"errors"
	"net/http"
	"time"
)

var errSelfCheck = errors.New("isolated site check did not complete")

func localStatusProbe(ctx context.Context, root string, site localSite, userAgent string) (int, error) {
	if roleOwnership(root, "sensor") != "held" {
		return 0, errSelfCheck
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	transport := &http.Transport{Proxy: nil, DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 16 << 10}
	defer transport.CloseIdleConnections()
	node, err := site.roleConfig(root, "sensor")
	if err != nil {
		return 0, errSelfCheck
	}
	origin, err := site.sensorProbe(transport, node)
	if err != nil {
		return 0, errSelfCheck
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/api/status", nil)
	if err != nil {
		return 0, errSelfCheck
	}
	req.Header.Set("User-Agent", userAgent)
	// One direct request. RoundTrip never follows redirects or attaches
	// authentication, and the fixed numeric address never needs DNS.
	res, err := transport.RoundTrip(req)
	if err != nil {
		return 0, errSelfCheck
	}
	defer res.Body.Close()
	var sample struct {
		Status      string `json:"status"`
		Environment string `json:"environment"`
	}
	if res.StatusCode != http.StatusOK || !boundedSiteJSON(res.Body, &sample) || sample.Status != "ok" || sample.Environment != "staging" ||
		roleOwnership(root, "sensor") != "held" {
		return res.StatusCode, errSelfCheck
	}
	return res.StatusCode, nil
}
