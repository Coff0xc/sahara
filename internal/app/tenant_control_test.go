package app

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

func TestSharedTenantCenterActualControlIsolation(t *testing.T) {
	type tenantFixture struct {
		root, host, binding, delivery, operatorKey string
		control, sensor                            config.Config
	}
	create := func(id string) tenantFixture {
		t.Helper()
		root, site := testLocalSite(t)
		cfg, err := site.roleConfig(root, "control")
		if err != nil {
			t.Fatal(err)
		}
		node, err := site.roleConfig(root, "sensor")
		if err != nil {
			t.Fatal(err)
		}
		binding := id + "/region-a/site-a/region-a"
		profile, err := os.OpenFile(filepath.Join(cfg.StateDir, ".env"), os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		_, err = fmt.Fprintf(profile, "\nTRAP_ENTERPRISE_SITE=%s\n", binding)
		if err := errors.Join(err, profile.Close()); err != nil {
			t.Fatal(err)
		}
		cfg.EnterpriseSite = binding
		keyFile := filepath.Join(siteSnapshotFolder(t), "analyst.token")
		registry := operator.Registry{StateDir: cfg.StateDir, AuditKey: cfg.AuditKey}
		if _, err := registry.Apply(t.Context(), operator.Mutation{ID: "tenant-analyst", Role: operator.Analyst, Action: "create",
			Lifetime: time.Hour, Output: keyFile, Password: []byte("synthetic tenant operator fixture")}, time.Now()); err != nil {
			t.Fatal(err)
		}
		key, err := os.ReadFile(keyFile)
		if err != nil {
			t.Fatal(err)
		}
		db, err := store.Open(t.Context(), filepath.Join(cfg.StateDir, "control.db"), cfg.AuditKey)
		if err != nil {
			t.Fatal(err)
		}
		// Seed only an existing terminal notification state. The worker
		// never dispatches this synthetic canceled/terminal fixture.
		connector, event, deliveryID := uuid.NewString(), uuid.NewString(), id+"-delivery"
		if err := db.Write(t.Context(), func(tx *sql.Tx) error {
			if _, err := tx.Exec(`INSERT INTO connectors(id,label,url,secret,status,version,created,updated)
 VALUES(?,?,'https://example.invalid','synthetic','disabled',1,1,1)`, connector, id+"-connector"); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO notification_events(id,kind,payload,created) VALUES(?,'test','{}',1)`, event); err != nil {
				return err
			}
			_, err := tx.Exec(`INSERT INTO notification_deliveries(id,connector_id,event_id,status,attempts,next_attempt,created,updated,connector_version)
 VALUES(?,?,?,'canceled',0,0,1,1,1)`, deliveryID, connector, event)
			return err
		}); err != nil {
			db.Close()
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		return tenantFixture{root: root, host: id + ".sahara.localhost", binding: binding, delivery: deliveryID,
			operatorKey: strings.TrimSpace(string(key)), control: cfg, sensor: node}
	}
	a, b := create("tenant-a"), create("tenant-b")
	manifest := controlTenantManifest{Version: 1, Tenants: []controlTenantSpec{
		{Host: a.host, StateDir: a.control.StateDir, Binding: a.binding},
		{Host: b.host, StateDir: b.control.StateDir, Binding: b.binding},
	}}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(siteSnapshotFolder(t), "tenant-manifest.json")
	if err := privatefile.WriteExclusive(path, raw); err != nil {
		t.Fatal(err)
	}
	configs, err := readControlTenantManifest(path)
	if err != nil {
		t.Fatal(err)
	}
	duplicate := append([]control.TenantConfig(nil), configs...)
	duplicate[1].Config.StateDir = duplicate[0].Config.StateDir
	if err := control.ValidateTenantConfigs(duplicate); !errors.Is(err, control.ErrTenantCenter) {
		t.Fatal("overlapping state directories accepted", err)
	}
	duplicate = append([]control.TenantConfig(nil), configs...)
	duplicate[1].Config.AdminToken = duplicate[0].Config.AdminToken
	if err := control.ValidateTenantConfigs(duplicate); !errors.Is(err, control.ErrTenantCenter) {
		t.Fatal("shared tenant administrator credential accepted", err)
	}
	listener := wizardPort(t)
	address := listener.Addr().String()
	port := fmt.Sprint(listener.Addr().(*net.TCPAddr).Port)
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, []string{"serve", "control", "--tenant-manifest", path, "--host", "127.0.0.1", "--port", port}, io.Discard, io.Discard)
	}()
	stopped := false
	defer func() {
		cancel()
		if !stopped {
			<-done
		}
	}()
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil}}
	defer client.CloseIdleConnections()
	request := func(host, method, route, token string, input any) (int, []byte, error) {
		var body io.Reader
		if input != nil {
			data, err := json.Marshal(input)
			if err != nil {
				return 0, nil, err
			}
			body = bytes.NewReader(data)
		}
		req, err := http.NewRequestWithContext(ctx, method, "http://"+address+route, body)
		if err != nil {
			return 0, nil, err
		}
		req.Host = host
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if input != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := client.Do(req)
		if err != nil {
			return 0, nil, err
		}
		defer res.Body.Close()
		data, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		return res.StatusCode, data, err
	}
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	for {
		if status, _, err := request(a.host, "GET", "/readyz", "", nil); err == nil && status == 200 {
			break
		}
		select {
		case err := <-done:
			stopped = true
			t.Fatal("shared normal control failed to start", err)
		case <-deadline.C:
			t.Fatal("shared control did not become ready")
		case <-time.After(25 * time.Millisecond):
		}
	}
	check := func(host, method, route, token string, input any, want int) []byte {
		t.Helper()
		status, data, err := request(host, method, route, token, input)
		if err != nil || status != want {
			t.Fatalf("%s %s: status %d, expected %d, error %v", method, route, status, want, err)
		}
		return data
	}
	check(b.host, "GET", "/readyz", "", nil, 200)
	check("unregistered.sahara.localhost", "GET", "/api/v1/sessions", a.control.AdminToken, nil, 421)
	check(b.host, "GET", "/api/v1/sessions", a.control.AdminToken, nil, 401)
	check(a.host, "GET", "/api/v1/sessions", b.control.AdminToken, nil, 401)
	login := func(target tenantFixture) string {
		t.Helper()
		var login struct{ Token string }
		if json.Unmarshal(check(target.host, "POST", "/api/v1/operator/session", target.operatorKey,
			map[string]string{"password": "synthetic tenant operator fixture"}, 201), &login) != nil || login.Token == "" {
			t.Fatal("named tenant account did not establish its own session")
		}
		return login.Token
	}
	aOperator, bOperator := login(a), login(b)
	check(a.host, "GET", "/api/v1/operator/session", aOperator, nil, 200)
	check(b.host, "GET", "/api/v1/operator/session", bOperator, nil, 200)
	check(a.host, "GET", "/api/v1/operator/session", bOperator, nil, 401)
	check(b.host, "GET", "/api/v1/operator/session", aOperator, nil, 401)
	observe := func(target tenantFixture, token, id string, want int) {
		t.Helper()
		observation := model.Observation{EventID: uuid.MustParse(id), SensorID: target.sensor.SensorID, SessionKey: strings.Repeat("a", 64),
			PeerRef: strings.Repeat("b", 24), Transport: "http", Method: "GET", Target: "status", Respond: false}
		check(target.host, "POST", "/internal/v1/interact", token, observation, want)
	}
	aID, bID, sharedID, rejectedID := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	observe(a, a.sensor.SensorToken, aID, 200)
	observe(b, b.sensor.SensorToken, bID, 200)
	observe(a, a.sensor.SensorToken, sharedID, 200)
	observe(b, b.sensor.SensorToken, sharedID, 200)
	observe(b, a.sensor.SensorToken, rejectedID, 401)
	// An authentic local reservation exercises only the persisted budget.
	// It deliberately makes no model request. A synthetic terminal alert
	// points to an actually retained normal observation in tenant A.
	alertID := uuid.NewString()
	aStore, err := store.Open(t.Context(), filepath.Join(a.control.StateDir, "control.db"), a.control.AuditKey)
	if err != nil {
		t.Fatal(err)
	}
	var aSession string
	if err := aStore.DB.QueryRow("SELECT session_id FROM events WHERE id=?", aID).Scan(&aSession); err != nil {
		aStore.Close()
		t.Fatal(err)
	}
	reserved, err := aStore.ReserveModelCallBudget(t.Context(), aSession, 10, 5, uuid.NewString(), "local-fixture")
	if err != nil || !reserved {
		aStore.Close()
		t.Fatal("real tenant-local budget reservation failed", err)
	}
	if _, err := aStore.DB.Exec(`INSERT INTO alerts(id,session_id,severity,status,created,updated,version)
 VALUES(?,?,'high','open',1,1,1)`, alertID, aSession); err != nil {
		aStore.Close()
		t.Fatal(err)
	}
	if err := aStore.Close(); err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct {
		fixture tenantFixture
		calls   int
	}{{a, 1}, {b, 0}} {
		var audit struct {
			Calls int `json:"calls_today"`
			Model struct {
				Reserved int `json:"reserved_calls"`
				Closed   int `json:"closed_calls"`
			} `json:"model_call_reconciliation"`
		}
		if json.Unmarshal(check(item.fixture.host, "GET", "/api/v1/model-audit", item.fixture.control.AdminToken, nil, 200), &audit) != nil ||
			audit.Calls != item.calls || audit.Model.Reserved != item.calls || audit.Model.Closed != 0 {
			t.Fatal("tenant budget read crossed a reservation boundary")
		}
	}
	if !bytes.Contains(check(a.host, "GET", "/api/v1/alerts", a.control.AdminToken, nil, 200), []byte(alertID)) ||
		bytes.Contains(check(b.host, "GET", "/api/v1/alerts", b.control.AdminToken, nil, 200), []byte(alertID)) {
		t.Fatal("tenant alert was not isolated")
	}
	const reviewRoute = "/api/v1/automation?slot=1"
	check(a.host, "PUT", reviewRoute, a.control.AdminToken, map[string]any{"confirm": true, "expected": 0,
		"config": map[string]any{"enabled": true, "assist": false, "triggers": []string{"visit"}, "task": "check_event_gap"}}, 200)
	reviewEvent := uuid.NewString()
	observe(a, a.sensor.SensorToken, reviewEvent, 200)
	reviewDeadline := time.NewTimer(12 * time.Second)
	defer reviewDeadline.Stop()
	for !bytes.Contains(check(a.host, "GET", reviewRoute, a.control.AdminToken, nil, 200), []byte(reviewEvent)) {
		select {
		case <-reviewDeadline.C:
			t.Fatal("tenant's actual background read-only review did not commit")
		case <-time.After(100 * time.Millisecond):
		}
	}
	var otherReview struct {
		Rule struct{ Version int }
		Runs []json.RawMessage
	}
	if json.Unmarshal(check(b.host, "GET", reviewRoute, b.control.AdminToken, nil, 200), &otherReview) != nil || otherReview.Rule.Version != 0 || len(otherReview.Runs) != 0 {
		t.Fatal("another tenant's background queue gained a rule or result")
	}
	for _, pair := range []struct {
		own, other tenantFixture
		ownID      string
		otherID    string
	}{{a, b, aID, bID}, {b, a, bID, aID}} {
		for _, query := range []struct {
			id   string
			want int
		}{{pair.ownID, 1}, {sharedID, 1}, {pair.otherID, 0}, {rejectedID, 0}} {
			var page struct{ Items []store.EventMatch }
			data := check(pair.own.host, "POST", "/api/v1/event-search", pair.own.control.AdminToken, store.EventSearch{EventID: query.id, Limit: 10}, 200)
			if json.Unmarshal(data, &page) != nil || len(page.Items) != query.want || query.want == 1 && page.Items[0].ID != query.id {
				t.Fatal("tenant event search crossed a source boundary")
			}
		}
		feed := check(pair.own.host, "GET", "/api/v1/events/siem", pair.own.control.AdminToken, nil, 200)
		if !bytes.Contains(feed, []byte(pair.ownID)) || !bytes.Contains(feed, []byte(sharedID)) || bytes.Contains(feed, []byte(pair.otherID)) {
			t.Fatal("tenant export exposed another tenant's event")
		}
		deliveries := check(pair.own.host, "GET", "/api/v1/deliveries?status=canceled", pair.own.control.AdminToken, nil, 200)
		if !bytes.Contains(deliveries, []byte(pair.own.delivery)) || bytes.Contains(deliveries, []byte(pair.other.delivery)) {
			t.Fatal("tenant notification queue exposed another tenant's delivery")
		}
		check(pair.own.host, "POST", "/api/v1/deliveries/"+pair.other.delivery+"/cancel", pair.own.control.AdminToken, map[string]any{}, 404)
	}
	createCase := func(target tenantFixture, id string) casework.Case {
		t.Helper()
		var record casework.Case
		data := check(target.host, "POST", "/api/v1/cases", target.control.AdminToken, map[string]string{"event_id": id}, 200)
		if json.Unmarshal(data, &record) != nil || record.Anchor != id {
			t.Fatal("case creation did not bind its own anchor")
		}
		return record
	}
	aCase, bCase := createCase(a, aID), createCase(b, bID)
	check(a.host, "GET", "/api/v1/cases/"+aCase.ID, a.control.AdminToken, nil, 200)
	check(b.host, "GET", "/api/v1/cases/"+bCase.ID, b.control.AdminToken, nil, 200)
	check(a.host, "GET", "/api/v1/cases/"+bCase.ID, a.control.AdminToken, nil, 404)
	check(b.host, "GET", "/api/v1/cases/"+aCase.ID, b.control.AdminToken, nil, 404)
	cancel()
	if err := <-done; err != nil {
		stopped = true
		t.Fatal("shared control did not stop cleanly", err)
	}
	stopped = true
	wrong := a.control
	wrong.EnterpriseSite = b.binding
	if server, err := control.New(t.Context(), wrong); !errors.Is(err, enterprise.ErrScope) {
		if server != nil {
			_ = server.Close()
		}
		t.Fatal("ordinary control startup accepted a persisted tenant as a different tenant", err)
	}
	backupDir := filepath.Join(siteSnapshotFolder(t), "tenant-a-checkpoints")
	var response bytes.Buffer
	if err := Run(t.Context(), []string{"checkpoint", "--site", a.root, "--directory", backupDir}, &response, io.Discard); err != nil {
		t.Fatal(err)
	}
	var checkpoint checkpointReport
	if json.Unmarshal(response.Bytes(), &checkpoint) != nil || checkpoint.Name == "" || !checkpoint.Recovery.AuditKeyExercised {
		t.Fatal("tenant checkpoint was not independently verified")
	}
	restored := filepath.Join(siteSnapshotFolder(t), "tenant-a-restored")
	if err := Run(t.Context(), []string{"checkpoint", "--site", a.root, "--verify", filepath.Join(backupDir, checkpoint.Name), "--restore-to", restored}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(t.Context(), filepath.Join(restored, "control.db"), a.control.AuditKey)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.CheckSharedTenantBinding(t.Context(), a.binding); err != nil {
		t.Fatal("restored tenant binding", err)
	}
	if err := db.CheckSharedTenantBinding(t.Context(), b.binding); !errors.Is(err, enterprise.ErrScope) {
		t.Fatal("restored checkpoint accepted a foreign tenant binding", err)
	}
	var events, cases, deliveries int
	if err := db.DB.QueryRow(`SELECT (SELECT count(*) FROM events WHERE id IN (?,?)),
 (SELECT count(*) FROM investigation_cases WHERE id=?),
 (SELECT count(*) FROM notification_deliveries WHERE id=?)`, aID, sharedID, aCase.ID, a.delivery).Scan(&events, &cases, &deliveries); err != nil || events != 2 || cases != 1 || deliveries != 1 {
		t.Fatal("restored tenant checkpoint lost its own data", err)
	}
	if err := db.DB.QueryRow(`SELECT (SELECT count(*) FROM events WHERE id=?),
 (SELECT count(*) FROM investigation_cases WHERE id=?),
 (SELECT count(*) FROM notification_deliveries WHERE id=?)`, bID, bCase.ID, b.delivery).Scan(&events, &cases, &deliveries); err != nil || events != 0 || cases != 0 || deliveries != 0 {
		t.Fatal("restored checkpoint included another tenant", err)
	}
	t.Log("one real control listener served two independently bound stores; cross-account, event, queue, case, export and restored database isolation verified")
}
