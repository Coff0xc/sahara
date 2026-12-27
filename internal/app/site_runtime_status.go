package app

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/siteprocess"
	"github.com/Coff0xc/sahara/internal/storage"
)

type siteRoleStatus struct {
	Role    string `json:"role"`
	Port    int    `json:"port"`
	State   string `json:"state"`
	Owned   bool   `json:"listener_lock_held"`
	Pending *int   `json:"pending,omitempty"`
	Fresh   *bool  `json:"control_fresh,omitempty"`
	Age     *int64 `json:"sample_age_seconds,omitempty"`
	queue   *pilotQueueStats
}

type siteRuntimeStatus struct {
	Checked        time.Time        `json:"checked_at"`
	Retirement     string           `json:"retirement,omitempty"`
	Ready          bool             `json:"ready"`
	TLS            bool             `json:"control_tls"`
	SensorTLS      bool             `json:"sensor_tls"`
	Roles          []siteRoleStatus `json:"roles"`
	RestartHistory []restartEvent   `json:"restart_history,omitempty"`
	RestartError   bool             `json:"restart_history_unverified,omitempty"`
}

type siteReadyKey struct{}

func siteRoleContext(ctx context.Context, root, role string) context.Context {
	notify, _ := ctx.Value(siteReadyKey{}).(func() error)
	if notify != nil && role != "control" {
		ctx = siteprocess.WithControlGuard(ctx, func() bool { return roleOwnership(root, "control") == "held" })
	}
	return siteprocess.WithBinding(ctx, func() (func(), error) {
		f, err := storage.OpenPrivate(filepath.Join(root, role, ".env"))
		if err != nil {
			return nil, errSiteBusy
		}
		// A read-only status check may briefly hold a shared lock.
		for retry := 0; ; retry++ {
			err = lockSiteFile(f, true)
			if err == nil {
				break
			}
			if !lockConflict(err) || retry >= 5 || ctx.Err() != nil {
				f.Close()
				return nil, errSiteBusy
			}
			time.Sleep(10 * time.Millisecond)
		}
		release := func() { unlockSiteFile(f); _ = f.Close() }
		if notify != nil {
			if err := notify(); err != nil {
				release()
				return nil, err
			}
		}
		return release, nil
	})
}

// Probe a shared lock on the already existing role profile. No PID file or
// health record is created. A failed ACL check is never proof of ownership.
func roleOwnership(root, role string) string {
	f, err := storage.OpenPrivate(filepath.Join(root, role, ".env"))
	if err != nil {
		return "unknown"
	}
	defer f.Close()
	if err := lockSiteFile(f, false); err != nil {
		if lockConflict(err) {
			return "held"
		}
		return "unknown"
	}
	unlockSiteFile(f)
	return "unmanaged_or_stopped"
}

func siteRuntimeFlags(name string, args []string, stderr io.Writer, asJSON *bool, restart ...*restartPolicy) (string, error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("site", defaultLocalSite, "local site created by setup")
	if asJSON != nil {
		fs.BoolVar(asJSON, "json", false, "print a machine-readable status")
	}
	if len(restart) > 0 {
		restart[0].flags(fs)
	}
	if err := fs.Parse(args); err != nil {
		return "", err
	}
	if fs.NArg() != 0 {
		return "", errors.New("choose a single local --site directory")
	}
	if len(restart) > 0 && restart[0].wal && restart[0].limit == 0 {
		return "", errRestartOptions
	}
	return storage.CanonicalDirectory(*dir)
}

func runSiteStatus(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	var asJSON bool
	root, err := siteRuntimeFlags("status", args, stderr, &asJSON)
	if err != nil {
		return err
	}
	site, err := readLocalSite(root)
	if err != nil {
		return err
	}
	if stateErr := requireSiteActive(root); stateErr != nil {
		state, label := "unknown", "停用标记无法核验，请保留现场并检查原始备份。"
		if errors.Is(stateErr, errSiteRetired) {
			state, label = "disabled", "已标记停用。请使用 site-retire verify 核验原归档，再按需显式启用。"
		}
		report := siteRuntimeStatus{Checked: time.Now().UTC(), Retirement: state, Roles: []siteRoleStatus{}}
		if asJSON {
			err = json.NewEncoder(stdout).Encode(report)
		} else {
			_, err = fmt.Fprintln(stdout, label)
		}
		return errors.Join(stateErr, err)
	}
	node, err := site.roleConfig(root, "sensor")
	if err != nil {
		return errors.New("invalid local sensor profile")
	}
	report := siteRuntimeStatus{Checked: time.Now().UTC(), Ready: true, SensorTLS: node.SensorTLSCert != "", TLS: node.ControlURL == "https://"+site.address("control")}
	if _, statErr := os.Lstat(filepath.Join(root, "control", restartFile)); !errors.Is(statErr, os.ErrNotExist) {
		hub, cfgErr := site.roleConfig(root, "control")
		history, readErr := loadRestartJournal(root, hub.AuditKey)
		if cfgErr != nil || readErr != nil || len(history.Events) == 0 {
			report.RestartError = true
		} else {
			report.RestartHistory = history.Events
		}
	}
	for _, role := range localRoles {
		status := siteStatusFor(ctx, root, site, node, role, time.Time{})
		if ctx.Err() != nil {
			return ctx.Err()
		}
		report.Roles = append(report.Roles, status)
		report.Ready = report.Ready && status.State == "ready"
	}
	if asJSON {
		if err := json.NewEncoder(stdout).Encode(report); err != nil {
			return err
		}
	} else {
		labels := map[string]string{"ready": "就绪", "degraded": "受限", "unmanaged_or_stopped": "已停止或不受本机管理", "unknown": "无法核验", "stale": "状态已过期"}
		if n := len(report.RestartHistory); n > 0 {
			last := report.RestartHistory[n-1]
			if _, err := fmt.Fprintf(stdout, "上次托管记录  %s  %s  重启次数 %d/%d（当前状态以角色核验为准）\n", time.Unix(last.Time, 0).UTC().Format(time.RFC3339), last.State, last.Attempt, last.Limit); err != nil {
				return err
			}
		}
		for _, r := range report.Roles {
			detail := ""
			if r.Pending != nil {
				detail = fmt.Sprintf("，待发 %d 条", *r.Pending)
			}
			if r.Role == "sensor" && report.SensorTLS {
				detail = "，HTTPS" + detail
			}
			if _, err := fmt.Fprintf(stdout, "%s  127.0.0.1:%d  %s%s\n", r.Role, r.Port, labels[r.State], detail); err != nil {
				return err
			}
		}
	}
	if report.RestartError {
		return errRestartJournal
	}
	if !report.Ready {
		return errors.New("local site readiness is incomplete; review the role status")
	}
	return nil
}

func siteStatusFor(ctx context.Context, root string, site localSite, node config.Config, role string, since time.Time) siteRoleStatus {
	status := siteRoleStatus{Role: role, Port: map[string]int{"control": site.Control, "sensor": site.HTTP, "terminal": site.SSH}[role], State: roleOwnership(root, role)}
	if status.State != "held" {
		return status
	}
	status.Owned = true
	status.State = "unknown"
	if role == "terminal" {
		status.terminalSample(root, since)
	} else {
		status.httpSample(ctx, site, node)
	}
	if roleOwnership(root, role) != "held" {
		return siteRoleStatus{Role: role, Port: status.Port, State: "unknown"}
	}
	return status
}

func boundedSiteJSON(r io.Reader, out any) bool {
	raw, err := io.ReadAll(io.LimitReader(r, (64<<10)+1))
	return err == nil && len(raw) <= 64<<10 && canonical.ValidateUniqueJSONKeys(raw) == nil && json.Unmarshal(raw, out) == nil
}

func (s *siteRoleStatus) terminalSample(root string, since time.Time) {
	f, err := storage.OpenPrivate(filepath.Join(root, "terminal", "terminal-health.json"))
	if err != nil {
		return
	}
	defer f.Close()
	var health struct {
		Updated   float64          `json:"updated"`
		Listening *bool            `json:"listening"`
		Pending   *int             `json:"pending"`
		Queue     *pilotQueueStats `json:"queue"`
	}
	if !boundedSiteJSON(f, &health) || health.Pending == nil || *health.Pending < 0 || health.Listening == nil || health.Updated <= 0 {
		return
	}
	elapsed := model.Epoch(time.Now()) - health.Updated
	if elapsed < -5 {
		return
	}
	age := int64(max(elapsed, 0))
	s.Age = &age
	if elapsed > 30 || !since.IsZero() && health.Updated < model.Epoch(since) {
		s.State = "stale"
		return
	}
	s.Pending = health.Pending
	s.queue = health.Queue
	if *health.Listening && *s.Pending == 0 {
		s.State = "ready"
	} else if *health.Listening {
		s.State = "degraded"
	}
}

func (s *siteRoleStatus) httpSample(ctx context.Context, site localSite, node config.Config) {
	probe, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	transport := &http.Transport{Proxy: nil, DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 16 << 10}
	defer transport.CloseIdleConnections()
	var target string
	if s.Role == "control" {
		target = node.ControlURL + "/readyz"
		if node.ControlURL == "https://"+site.address("control") {
			info, err := os.Lstat(node.ControlCA)
			if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
				return
			}
			ca, err := os.Open(node.ControlCA)
			if err != nil {
				return
			}
			defer ca.Close()
			if opened, err := ca.Stat(); err != nil || !os.SameFile(opened, info) {
				return
			}
			raw, err := io.ReadAll(io.LimitReader(ca, (1<<20)+1))
			roots := x509.NewCertPool()
			if err != nil || len(raw) > 1<<20 || !roots.AppendCertsFromPEM(raw) {
				return
			}
			transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
		}
	} else {
		origin, err := site.sensorProbe(transport, node)
		if err != nil {
			return
		}
		target = origin + "/_sensor/healthz"
	}
	req, err := http.NewRequestWithContext(probe, http.MethodGet, target, nil)
	if err != nil {
		return
	}
	// No token, cookies, redirects or proxy settings are used by these probes.
	res, err := transport.RoundTrip(req)
	if err != nil {
		return
	}
	defer res.Body.Close()
	var result struct {
		Status  string           `json:"status"`
		Pending *int             `json:"pending"`
		Fresh   *bool            `json:"control_fresh"`
		Queue   *pilotQueueStats `json:"queue"`
	}
	if !boundedSiteJSON(res.Body, &result) {
		return
	}
	if s.Role == "control" {
		if res.StatusCode == http.StatusOK && result.Status == "ready" {
			s.State = "ready"
		} else if res.StatusCode == http.StatusServiceUnavailable {
			s.State = "degraded"
		}
		return
	}
	if result.Pending == nil || *result.Pending < 0 || result.Fresh == nil {
		return
	}
	s.Pending, s.Fresh = result.Pending, result.Fresh
	s.queue = result.Queue
	if res.StatusCode == http.StatusOK && result.Status == "ok" && *result.Fresh && *result.Pending == 0 {
		s.State = "ready"
	} else if res.StatusCode == http.StatusServiceUnavailable && result.Status == "degraded" {
		s.State = "degraded"
	}
}
