package traffic

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/testutil"
)

func TestListenerTrafficBoundedAndPrivate(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	var meter Meter
	if meter.Listener("not-an-allowed-label", l) != l || meter.Snapshot() != nil {
		t.Fatal("unknown label")
	}
	l = meter.Listener("ssh", l)
	c, err := net.DialTimeout("tcp4", l.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	s, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_ = s.SetDeadline(time.Now().Add(2 * time.Second))
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	const marker = "synthetic-fixture-marker"
	if _, err := io.WriteString(c, marker); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(s, make([]byte, len(marker))); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(s, "ok"); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(c, make([]byte, 2)); err != nil {
		t.Fatal(err)
	}
	meter.Limit("ssh")
	meter.Reject("ssh")
	meter.Reject("unexpected")
	active := meter.Snapshot()
	if !active.Valid("ssh") || active[0].Active != 1 || active[0].Closed != 0 || active[0].DurationMS != 0 {
		t.Fatal(active)
	}
	time.Sleep(3 * time.Millisecond)
	var wg sync.WaitGroup
	for range 24 {
		wg.Go(func() {
			if err := s.Close(); err != nil {
				t.Error(err)
			}
			if !meter.Snapshot().Valid("ssh") {
				t.Error("inconsistent lifecycle")
			}
		})
	}
	wg.Wait()
	after := meter.Snapshot()
	r := after[0]
	if len(after) != 1 || r.Accepted != 1 || r.Active != 0 || r.Closed != 1 || r.DurationMS < 1 || r.Received != uint64(len(marker)) || r.Sent != 2 || r.Rejected != 1 || r.Limited != 1 {
		t.Fatal(r)
	}
	raw, err := json.Marshal(after)
	if err != nil || strings.Contains(string(raw), marker) || strings.Contains(string(raw), "127.0.") || strings.Contains(string(raw), "unexpected") {
		t.Fatal("unbounded/private field")
	}
}

func TestListenerTrafficTLSCountsConnections(t *testing.T) {
	ca, pair := testutil.FleetTLS(t, time.Now())
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(ca)
	var meter Meter
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	s.Listener = meter.Listener("control", s.Listener)
	s.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
	s.Config.ConnState = HTTPState
	s.StartTLS()
	defer s.Close()
	for _, version := range []uint16{tls.VersionTLS12, tls.VersionTLS13} {
		client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: version, MaxVersion: version}}}
		for range 3 {
			resp, err := client.Get(s.URL)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
		}
		client.CloseIdleConnections()
	}
	s.Close()
	rows := meter.Snapshot()
	if !rows.Valid("control") || rows[0].TLS12 != 1 || rows[0].TLS13 != 1 || rows[0].TLSOther != 0 || rows[0].Accepted != 2 || rows[0].Closed != 2 || rows[0].Received == 0 || rows[0].Sent == 0 {
		t.Fatal(rows)
	}
}

func TestListenerTrafficValidation(t *testing.T) {
	bad := []Snapshot{
		nil, {{Protocol: "ssh"}}, {{Protocol: "control"}}, {{Protocol: "arbitrary"}},
		{{Protocol: "http"}, {Protocol: "http"}}, {{Protocol: "status"}, {Protocol: "ftp"}},
		{{Protocol: "http", Accepted: 1}}, {{Protocol: "http", Received: 1}},
		{{Protocol: "redis", Accepted: 1, Active: 1, TLS13: 1}},
		{{Protocol: "http", Accepted: 1, Closed: 1, TLS12: 1, TLS13: 1}},
		{{Protocol: "http", Accepted: 1, Closed: 1, Sent: 1 << 53}},
	}
	for i, rows := range bad {
		if rows.Valid("http") {
			t.Fatalf("accepted invalid sample %d", i)
		}
	}
	all := Snapshot{{Protocol: "ftp"}, {Protocol: "http"}, {Protocol: "mysql"}, {Protocol: "redis"}, {Protocol: "smtp"}, {Protocol: "status"}, {Protocol: "telnet"}}
	if !all.Valid("http") || all.Valid("ssh") || all.Valid("agent") {
		t.Fatal("wrong owner")
	}
}
