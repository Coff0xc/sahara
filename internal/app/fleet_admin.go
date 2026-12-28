package app

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/fleet"
)

var (
	errFleetAdminArgs     = errors.New("expected fleet prepare, activate or status with one HTTPS origin, private CA, admin token and operation options")
	errFleetAdminToken    = errors.New("expected a private, single-line admin *.token file")
	errFleetAdminConfirm  = errors.New("confirmation does not match the verified batch SHA256")
	errFleetAdminClock    = errors.New("fleet enrollment outside its validity period, check time and use status")
	errFleetAdminResponse = errors.New("fleet response failed verification")
	errFleetAdminRequest  = errors.New("fleet HTTPS request failed, check the exact origin, CA and control service")
	errFleetAdminUnknown  = errors.New("activation unconfirmed, use fleet status with the same directory before any retry")
)

type fleetAdmin struct {
	op, origin, tokenFile, caFile, planFile, dir, confirm string
	ca                                                    []byte
	output                                                fleetOutput
}

func runFleetAdmin(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errFleetAdminArgs
	}
	c := fleetAdmin{op: args[0]}
	fs := flag.NewFlagSet("fleet "+c.op, flag.ContinueOnError)
	// Avoid echoing pasted arguments, including flags and file contents.
	fs.SetOutput(io.Discard)
	set := func(dst *string, name, help string) {
		fs.Func(name, help, func(s string) error {
			if *dst != "" || strings.TrimSpace(s) == "" {
				return errFleetAdminArgs
			}
			*dst = s
			return nil
		})
	}
	set(&c.origin, "origin", "exact HTTPS control origin without a path")
	set(&c.caFile, "ca-file", "private copy of the trusted CA (*.pem)")
	set(&c.tokenFile, "token-file", "private administrator token (*.token)")
	switch c.op {
	case "prepare":
		set(&c.planFile, "plan", "private fleet plan JSON")
		set(&c.dir, "output", "new batch directory in an existing private parent")
	case "status", "activate":
		set(&c.dir, "directory", "complete, private fleet batch directory")
		if c.op == "activate" {
			set(&c.confirm, "confirm-sha256", "previously verified batch SHA256")
		}
	default:
		return errFleetAdminArgs
	}
	err := fs.Parse(args[1:])
	if errors.Is(err, flag.ErrHelp) {
		fs.SetOutput(stderr)
		fs.PrintDefaults()
		return nil
	}
	if err != nil || fs.NArg() != 0 || !fleet.ValidOrigin(c.origin) || filepath.Ext(c.caFile) != ".pem" ||
		filepath.Ext(c.tokenFile) != ".token" || c.dir == "" || c.op == "prepare" && c.planFile == "" ||
		c.op == "activate" && len(c.confirm) != 64 {
		return errFleetAdminArgs
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	c.dir, err = fleetAdminPath(c.dir, c.op == "prepare")
	if err != nil {
		return err
	}
	if c.op == "prepare" {
		c.output, err = pinFleetOutput(c.dir)
		if err != nil {
			return err
		}
	}
	c.ca, err = readFleetAdminFile(c.caFile, fleet.MaxCABytes)
	if err != nil || fleet.CheckCA(c.ca, time.Now()) != nil {
		return fleet.ErrCA
	}
	if c.op == "prepare" {
		plan, err := c.plan()
		if err != nil {
			return err
		}
		var batch fleet.Batch
		if err := c.post(ctx, plan, http.StatusCreated, &batch); err != nil {
			return err
		}
		if !batch.Match(plan) || !bytes.Equal(batch.CA, c.ca) {
			return fleet.ErrBatch
		}
		if !batchReady(batch) {
			return errFleetAdminClock
		}
		if err := c.save(ctx, batch); err != nil {
			return err
		}
		_, err = fmt.Fprintln(stdout, batch.Digest())
		return err
	}
	batch, err := c.load()
	if err != nil {
		return err
	}
	if c.op == "activate" {
		if c.confirm != batch.Digest() {
			return errFleetAdminConfirm
		}
		if !batchReady(batch) {
			return errFleetAdminClock
		}
	}
	var status fleet.Status
	err = c.post(ctx, batch, http.StatusOK, &status)
	if err == nil && (!validFleetStatus(batch, status) || c.op == "activate" && status.State != "active") {
		err = errFleetAdminResponse
	}
	if err != nil {
		if c.op == "activate" && !errors.Is(err, errFleetAdminToken) {
			return errors.Join(err, errFleetAdminUnknown)
		}
		return err
	}
	err = json.NewEncoder(stdout).Encode(status)
	if err != nil && c.op == "activate" {
		return errors.Join(err, errFleetAdminUnknown)
	}
	return err
}

func batchReady(b fleet.Batch) bool {
	now := time.Now().Unix()
	return b.Created <= now && now < b.Expires && fleet.CheckCA(b.CA, time.Unix(b.Expires, 0)) == nil
}

func validFleetStatus(b fleet.Batch, s fleet.Status) bool {
	if s.BatchID != b.BatchID || s.Digest != b.Digest() || s.Created != b.Created ||
		s.Expires != b.Expires || len(s.Nodes) != len(b.Nodes) {
		return false
	}
	active, missing := 0, 0
	for i, n := range s.Nodes {
		if n.ID != b.Nodes[i].ID {
			return false
		}
		switch {
		case n.State == "unregistered" && n.Version == 0:
			missing++
		case n.State == "active" && n.Version == 1:
			active++
		case n.State == "changed" && n.Version >= 1, n.State == "revoked" && n.Version >= 2:
		default:
			return false
		}
	}
	switch s.State {
	case "active":
		return active == len(b.Nodes)
	case "prepared", "expired":
		return missing == len(b.Nodes)
	case "conflict":
		// Capacity can be exhausted even when none of the IDs exist yet.
		return active < len(b.Nodes)
	}
	return false
}

// The CLI never resolves a control URL from a returned batch. Every POST
// goes to the origin and CA pinned independently by the administrator.
func (c fleetAdmin) post(ctx context.Context, payload any, want int, dst any) error {
	body, err := json.Marshal(payload)
	maxBody := fleet.MaxBatchBytes
	if c.op == "recover" {
		maxBody = fleet.MaxRecoveryBytes
	}
	if err != nil || len(body) > maxBody {
		return fleet.ErrBatch
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.origin+"/api/v1/fleet/"+c.op, bytes.NewReader(body))
	if err != nil {
		return errFleetAdminArgs
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(c.ca) {
		return fleet.ErrCA
	}
	client := &http.Client{
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			Proxy: nil, DisableCompression: true, DisableKeepAlives: true,
			MaxResponseHeaderBytes: 32 << 10, TLSHandshakeTimeout: 8 * time.Second,
			TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
		},
	}
	defer client.CloseIdleConnections()
	raw, err := readFleetAdminFile(c.tokenFile, 507)
	if err != nil {
		return errFleetAdminToken
	}
	defer clear(raw)
	token := bytes.TrimSuffix(raw, []byte("\n"))
	if len(token) < len(raw) {
		token = bytes.TrimSuffix(token, []byte("\r"))
	}
	if len(token) < 32 || len(token) > 505 {
		return errFleetAdminToken
	}
	for _, ch := range token {
		if ch < 33 || ch > 126 {
			return errFleetAdminToken
		}
	}
	req.Header.Set("Authorization", "Bearer "+string(token))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if c.op == "activate" {
		req.Header.Set("X-Sahara-Fleet-Confirm", c.confirm)
	}
	if c.op == "recover" {
		request, ok := payload.(fleet.Recovery)
		if !ok || request.Archive != c.confirm {
			return errFleetAdminConfirm
		}
		req.Header.Set("X-Sahara-Fleet-Confirm", c.confirm)
		req.Header.Set("X-Sahara-Fleet-Witness", request.Witness.Digest())
	}
	res, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errFleetAdminRequest
	}
	defer res.Body.Close()
	if res.StatusCode != want {
		return fmt.Errorf("fleet %s refused (HTTP %d)", c.op, res.StatusCode)
	}
	media, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if err != nil || len(res.Header.Values("Content-Type")) != 1 || media != "application/json" ||
		len(res.Header.Values("Content-Encoding")) != 0 {
		return errFleetAdminResponse
	}
	limit := 32 << 10
	if c.op == "prepare" {
		limit = fleet.MaxBatchBytes + 1 // control's JSON encoder appends LF
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, int64(limit)+1))
	defer clear(data)
	if err != nil || len(data) > limit || !decodeFleetJSON(data, dst) {
		return errFleetAdminResponse
	}
	return nil
}
