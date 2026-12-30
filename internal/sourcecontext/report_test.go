package sourcecontext

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/agentmark"
)

const (
	scope55   = "tenant/east/site/east"
	session55 = "80ad23f1-bc88-4a9e-89ab-7114ef70da94"
	event55   = "6b624838-75de-45d7-a448-b3055d066df6"
	ref55     = "11111111111111111111111111111111"
)
const receiptExample = `{"site":"` + scope55 + `","session_id":"` + session55 + `","event_id":"` + event55 + `","source_ref":"` + ref55 + `","receipt_ref":"22222222222222222222222222222222","gateway_ref":"33333333333333333333333333333333","valid_from":"2026-11-06T23:30:00Z","valid_until":"2026-11-07T01:00:00Z"}`
const bundleExample = `{"format":"sahara-source-indicators-v2","published_at":"2026-11-07T00:00:00Z","expires_at":"2026-11-07T02:00:00Z","entries":[` + exampleRow + `],"tor_bulk":"# synthetic\r\n` + fixtureIP + `\r\n` + fixtureIP + `\n","vpn":[` + receiptExample + `]}`

func findSignal(list []Signal, kind string) Signal {
	for _, s := range list {
		if s.Kind == kind {
			return s
		}
	}
	return Signal{}
}

func TestSourceSignalsOfflineBundle(t *testing.T) {
	state := indicatorPrivateDir(t)
	file, pin := indicatorRef(t, bundleExample)
	now := time.Date(2026, 11, 7, 0, 5, 0, 0, time.UTC)
	summary, err := CheckIndicators(state, file, pin, now)
	if err != nil || summary.Format != BundleFormat || summary.TorExits != 1 || summary.VPNReceipts != 1 || summary.Active != 1 {
		t.Fatal("wrong preflight", err)
	}
	local := OpenWithIndicators(state, "", "", file, pin)
	defer local.Close()
	read := func(site, session, event, source, ip string, observed, at time.Time) Report {
		var r Report
		local.AppendLocal(&r, site, session, event, source, ip, float64(observed.Unix()), at)
		raw, _ := json.Marshal(r)
		for _, secret := range []string{site, session, event, source, ip, pin, file, "333333333333", "222222222222"} {
			if secret != "" && strings.Contains(string(raw), secret) {
				t.Fatal("sensitive field in projection")
			}
		}
		return r
	}
	current := read(scope55, session55, event55, ref55, fixtureIP, now, now)
	for _, kind := range []string{"vpn", "tor", "indicator"} {
		if s := findSignal(current.Claims, kind); s.Version != pin[:16] || s.PublishedAt == 0 || s.ExpiresAt <= now.Unix() || s.Reliability != "moderate" {
			t.Fatal("missing current claim", kind)
		}
	}
	for _, r := range []Report{
		read("other/east/site/east", session55, event55, ref55, fixtureIP, now, now),
		read("", session55, event55, ref55, fixtureIP, now, now),
		read(scope55, event55, event55, ref55, fixtureIP, now, now),
		read(scope55, session55, session55, ref55, fixtureIP, now, now),
	} {
		if findSignal(r.Missing, "vpn").Kind == "" || len(r.Conflicts) != 0 || findSignal(r.Claims, "vpn").Kind != "" {
			t.Fatal("egress conflated with matching session")
		}
	}
	wrong := read(scope55, session55, event55, strings.Repeat("9", 32), fixtureIP, now, now)
	if findSignal(wrong.Conflicts, "vpn").Kind == "" {
		t.Fatal("source mismatch")
	}
	early := read(scope55, session55, event55, ref55, fixtureIP, now.Add(-time.Hour), now)
	if len(early.Claims) != 0 || findSignal(early.Conflicts, "vpn").Kind == "" {
		t.Fatal("window not checked")
	}
	expired := read(scope55, session55, event55, ref55, fixtureIP, now, now.Add(55*time.Minute))
	if !findSignal(expired.Missing, "vpn").Expired || findSignal(expired.Claims, "vpn").Kind != "" || findSignal(expired.Claims, "tor").Kind == "" {
		t.Fatal("receipt expiry")
	}
	stale := read(scope55, session55, event55, ref55, fixtureIP, now, now.Add(115*time.Minute))
	if len(stale.Claims) != 0 || !findSignal(stale.Missing, "tor").Expired || !findSignal(stale.Missing, "vpn").Expired {
		t.Fatal("bundle expiry")
	}
	private := read(scope55, session55, event55, ref55, "10.0.0.1", now, now)
	if len(private.Claims) != 1 || private.Claims[0].Kind != "vpn" {
		t.Fatal("private scope")
	}
	local.Close()
	if len(read(scope55, session55, event55, ref55, fixtureIP, now, now).Claims) != 0 {
		t.Fatal("closed reference")
	}
}

func TestSourceSignalsStrictBundle(t *testing.T) {
	for i, p := range [][2]string{
		{"# synthetic", "private.invalid"}, {"# synthetic", "127.0.0.1"}, {"# synthetic", "13.14.15.16/32"},
		{receiptExample, receiptExample + "," + receiptExample}, {receiptExample, "null"}, {"gateway_ref", "login"}, {"event_id", "event_ID"},
		{"02:00:00Z", "00:00:00Z"}, {scope55, "tenant"}, {"2026-11-06T23", "2026-10-06T23"},
		{`"vpn":`, `"vpn":[],"vpn":`}, {`"tor_bulk":`, `"source":`}, {"2026-11-07T02", "2026-11-08T02"},
	} {
		if _, err := parseIndicators([]byte(strings.Replace(bundleExample, p[0], p[1], 1))); err != ErrIndicatorFormat {
			t.Fatal("invalid bundle accepted", i)
		}
	}
}

func TestSourceSignalsSession(t *testing.T) {
	events := []Event{
		{Seq: 1, At: 1, Method: "GET", Signals: []string{"agent_ua_artex", "agent_ua_artex", agentmark.Header}},
		{Seq: 2, At: 3, Method: "POST", Language: "match", Clock: "unknown", Signals: []string{"agent_feed_header_synthetic", "agent_ua_artex"}},
		{Seq: 3, At: 9, Method: "POST", Language: "mismatch", Clock: "unknown", Signals: []string{agentmark.Adapt, agentmark.Adapt}, MCP: true},
	}
	now := time.Unix(11, 0)
	r := Session("http", events, false, now)
	if len(r.Observations) != 4 || len(r.Claims) != 3 || len(r.Conflicts) != 1 || !strings.Contains(findSignal(r.Observations, "cadence").Value, "4.000") ||
		findSignal(r.Observations, "protocol").Value != "HTTP / MCP" || findSignal(r.Claims, "self_time").Reliability != "unknown" || r.Conflicts[0].Kind != "self_language" {
		t.Fatal(r)
	}
	raw, _ := json.Marshal(r)
	if strings.Contains(string(raw), "synthetic") || strings.Count(string(raw), `"kind":"http_ua"`) != 1 {
		t.Fatal("leaked dynamic name or duplicate UA")
	}
	events[0].Signals = []string{"agent_ua_autopt", agentmark.Header}
	events[0].Language = "match"
	r = Session("http", events[:1], false, now)
	if len(r.Claims) != 2 || findSignal(r.Conflicts, "http_consistency").Kind == "" || findSignal(r.Missing, "cadence").Kind == "" {
		t.Fatal("partial declarations or unsupported confidence")
	}
	events[1].Seq = 4
	r = Session("http", events[:2], false, now)
	if findSignal(r.Missing, "integrity").Kind == "" || findSignal(r.Missing, "cadence").Kind == "" {
		t.Fatal("gap")
	}
	events[1].At = 0
	r = Session("ssh", events[:2], true, now)
	if findSignal(r.Conflicts, "cadence").Kind == "" || len(r.Claims) != 0 {
		t.Fatal("clock or protocol guard")
	}
}
