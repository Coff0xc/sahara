package sensor

import (
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/model"
	"github.com/google/uuid"
)

func TestHTTPFrameworkMarkers(t *testing.T) {
	r := httptest.NewRequest("POST", "/example", nil)
	r.Header.Set("User-Agent", "artex-agent")
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
	r.Header["x-ArTx-KEY"] = []string{"do-not-retain"}
	r.Header.Set("X-Artex-Replay-Nonce", "private-value")
	codes := markHTTP(r, "x=artex_write_probe", []model.Signal{model.SignalSensitivePath})
	if !slices.Equal(codes, []model.Signal{model.SignalSensitivePath, "agent_ua_artex", "agent_header_artex", "agent_probe_artex"}) {
		t.Fatal(codes)
	}
	obs := model.Observation{EventID: uuid.New(), SensorID: "edge-01-http", SessionKey: strings.Repeat("a", 64), PeerRef: strings.Repeat("a", 24), Transport: "http", Method: "POST", Target: "config", Signals: codes}
	if err := obs.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, code := range []model.Signal{"agent_ua_external", "agent_ua_hexstrike", "agent_probe_unknown", "agent_header_artex"} {
		obs.Signals = append(slices.Clone(codes), code)
		if obs.Validate() == nil {
			t.Fatal("invalid or repeated channel", code)
		}
	}
	obs.Signals = codes
	obs.Transport = "ssh"
	if obs.Validate() == nil {
		t.Fatal("non HTTP mark accepted")
	}
	r = httptest.NewRequest("POST", "/example", nil)
	r.Header.Set("X-Example", "X-Artx-Key")
	if got := markHTTP(r, "x=artex_write_probe", nil); len(got) != 0 {
		t.Fatal("read untyped body or unrelated header", got)
	}
	r.Header.Set("X-Artex-Replay-Nonce", "")
	if got := markHTTP(r, "", nil); !slices.Equal(got, []model.Signal{"agent_header_artex"}) {
		t.Fatal(got)
	}
}
