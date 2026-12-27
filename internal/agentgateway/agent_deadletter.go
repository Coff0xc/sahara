package agentgateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/controlclient"
	"github.com/Coff0xc/sahara/internal/delivery"
)

// New nodes first send the old heartbeat. A center can explicitly opt in
// and a rolling downgrade can reject the extension without blocking replay.
func (g *Gateway) sendHeartbeat(ctx context.Context, pending int) error {
	body := map[string]any{"sensor_id": g.Config.SensorID, "pending": pending}
	include := g.Config.NodeID != "" && g.reportDead.Load()
	if include {
		summary, err := g.Outbox.DeadSummary(ctx, g.now())
		if err != nil {
			return err
		}
		if summary.Valid() {
			body["agent_dead"] = summary
		} else {
			include = false
		}
	}
	send := func() ([]byte, error) {
		payload, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		return controlclient.Do(ctx, g.Config, g.Client, http.MethodPost, "/internal/v1/heartbeat", payload, maxControlResponse)
	}
	raw, err := send()
	var status *controlclient.StatusError
	if include && errors.As(err, &status) && (status.Status == http.StatusUnprocessableEntity || status.Status == http.StatusBadRequest) {
		g.reportDead.Store(false)
		delete(body, "agent_dead")
		raw, err = send()
	}
	if err != nil {
		return err
	}
	var reply struct {
		Status  string `json:"status"`
		Version int    `json:"agent_dead_version"`
	}
	g.reportDead.Store(json.Unmarshal(raw, &reply) == nil && reply.Status == "ok" && reply.Version == 1)
	return nil
}

// ReviewPreflight sends only the event identity and time to the configured
// control endpoint. Both queue admission and actual redelivery require it.
func ReviewPreflight(ctx context.Context, cfg config.Config, id string, observed float64) error {
	origin, err := url.Parse(cfg.ControlURL)
	if err != nil || origin.User != nil || origin.RawQuery != "" || origin.ForceQuery || origin.Fragment != "" || (origin.Path != "" && origin.Path != "/") || origin.RawPath != "" ||
		origin.Scheme != "https" && !(origin.Scheme == "http" && cfg.ControlAllowHTTP && net.ParseIP(origin.Hostname()).IsLoopback()) {
		return delivery.ErrDeadRetry
	}
	client, err := controlclient.New(cfg)
	if err != nil {
		return delivery.ErrDeadRetry
	}
	defer client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	request, err := json.Marshal(map[string]any{"event_id": id, "sensor_id": cfg.SensorID, "observed_at": observed})
	if err != nil {
		return delivery.ErrDeadRetry
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(cfg.ControlURL, "/")+"/internal/v1/agent-actions/preflight", bytes.NewReader(request))
	if err != nil {
		return delivery.ErrDeadRetry
	}
	req.Header.Set("Authorization", "Bearer "+cfg.SensorToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	response, err := client.Do(req)
	if err != nil {
		return delivery.ErrDeadRetry
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return delivery.ErrDeadRetry
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, 1025))
	var result map[string]string
	if err != nil || len(data) > 1024 || canonical.ValidateUniqueJSONKeys(data) != nil || json.Unmarshal(data, &result) != nil || len(result) != 2 ||
		result["status"] != "eligible" || result["event_id"] != id {
		return delivery.ErrDeadRetry
	}
	return nil
}

func (g *Gateway) reviewedDelivery(ctx context.Context, d delivery.Dispatch, payload []byte) error {
	a := d.Action
	if a.Validate(g.now()) != nil || ReviewPreflight(ctx, g.Config, a.EventID, a.ObservedAt) != nil {
		return delivery.ErrDeadRetry
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(g.Config.ControlURL, "/")+"/internal/v1/agent-actions", bytes.NewReader(payload))
	if err != nil {
		return delivery.ErrDeadRetry
	}
	req.Header.Set("Authorization", "Bearer "+g.Config.SensorToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := g.Client.Do(req)
	if err != nil {
		return delivery.ErrDeadRetry
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		return &controlclient.StatusError{Status: resp.StatusCode}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxControlResponse+1))
	var result map[string]json.RawMessage
	var id string
	if err != nil || len(data) > maxControlResponse || canonical.ValidateUniqueJSONKeys(data) != nil || json.Unmarshal(data, &result) != nil ||
		json.Unmarshal(result["event_id"], &id) != nil || id != a.EventID {
		return delivery.ErrDeadRetry
	}
	return nil
}
