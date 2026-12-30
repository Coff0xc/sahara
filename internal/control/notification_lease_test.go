package control

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/notify"
	"github.com/google/uuid"
)

func TestNotificationLeaseBrowser(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("requires Chrome")
	}
	f := newControlFixture(t)
	manager := f.server.Notifications
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	finish := func() { once.Do(func() { close(release) }) }
	receiver := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-release:
		case <-r.Context().Done():
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer receiver.Close()
	defer finish()
	manager.Client = receiver.Client()
	connector := uuid.NewString()
	if _, err := manager.Save(ctx, connector, notify.Input{URL: receiver.URL, Label: "Local synthetic fixture", Secret: strings.Repeat("s", 48)}); err != nil {
		t.Fatal(err)
	}
	if err := manager.Transition(ctx, connector, "approve", 1); err != nil {
		t.Fatal(err)
	}
	if err := f.server.Store.EnqueueNotification(ctx, "lease-console-fixture", "alert.raised", nil); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- manager.Dispatch(ctx) }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var token string
	if err := f.server.Store.DB.QueryRow("SELECT lease_token FROM notification_deliveries WHERE id=?", connector+":lease-console-fixture").Scan(&token); err != nil || token == "" {
		t.Fatal("missing actual worker claim", err)
	}
	sum := sha256.Sum256([]byte(token))
	digest := hex.EncodeToString(sum[:])
	response := f.request(t, http.MethodGet, "/api/v1/deliveries?status=sending", f.admin, nil)
	var data struct {
		Items []notify.Delivery `json:"items"`
	}
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &data) != nil || len(data.Items) != 1 || data.Items[0].Lease == nil || data.Items[0].Lease.State != "active" || data.Items[0].Lease.SHA256 != digest || strings.Contains(response.Body.String(), token) {
		t.Fatal("live delivery API failed to expose a protected lease observation")
	}
	hub := httptest.NewServer(f.server.Handler)
	defer hub.Close()
	runOpsConsole(t, python, `
import os
from playwright.sync_api import sync_playwright, expect
url, admin, digest = input(), input(), input()
with sync_playwright() as p:
    browser = p.chromium.launch(executable_path=os.environ.get('SAHARA_UI_CHROMIUM'), args=['--disable-background-networking','--no-proxy-server'])
    page = browser.new_page(viewport=dict(width=390,height=844))
    errors=[]
    page.on('pageerror',lambda e: errors.append(str(e)))
    page.set_default_timeout(7000)
    page.route('**/*',lambda r: r.continue_() if r.request.url.startswith(url+'/') else r.abort())
    page.goto(url)
    page.fill('#token:enabled',admin)
    page.click('#login-form button')
    page.click('[data-tab=operations].nav-button')
    page.select_option('#delivery-filter','sending')
    row=page.locator('#delivery-rows tr').first
    expect(row).to_contain_text('读取时租约有效')
    expect(row.locator('code[title]')).to_have_attribute('title',digest)
    page.locator('#console-language').click()
    expect(row).to_contain_text('Lease active when read')
    page.locator('#console-language').click()
    page.click('[data-tab=queue-review]')
    page.select_option('#qr-filters select','sending')
    expect(page.locator('#qr-items')).to_contain_text('读取时租约有效')
    assert page.evaluate('document.documentElement.scrollWidth <= window.innerWidth')
    assert not errors,errors
    browser.close()
`, []string{hub.URL, f.admin, digest})
	finish()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	response = f.request(t, http.MethodGet, "/api/v1/deliveries?status=delivered", f.admin, nil)
	data.Items = nil
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &data) != nil || len(data.Items) != 1 || data.Items[0].Lease != nil {
		t.Fatal("confirmed delivery retained stale active lease metadata")
	}
}
