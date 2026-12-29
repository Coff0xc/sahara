package agentmark

import (
	"slices"
	"strings"
	"testing"
)

func TestFrameworkCatalog(t *testing.T) {
	if len(Codes()) != 30 {
		t.Fatal("expected 26 UA, 3 probe and 1 header codes", Codes())
	}
	for _, a := range agents {
		if got := Detect("Sample ("+strings.ToUpper(a.token)+")", "", "", "", false); !slices.Equal(got, []string{"agent_ua_" + a.family}) {
			t.Fatal(a.token, got)
		}
	}
	for _, p := range probes {
		if got := Detect("", "", p.token+"=sample", "", false); !slices.Equal(got, []string{"agent_probe_" + p.family}) {
			t.Fatal(p.token, got)
		}
	}
	for _, s := range []string{"Cartex/1", "smartex-agent", "Artexample", "Mozilla/5.0", "ArtExVerifyX"} {
		if len(Detect(s, "/", "", "", false)) != 0 {
			t.Fatal("incorrect attribution", s)
		}
	}
	if Known("agent_ua_supplied") || Known("agent_header_other") {
		t.Fatal("unregistered code accepted")
	}
}
func TestFrameworkChannels(t *testing.T) {
	got := Detect("ArtExVerify/1.0", "/", "k=artex%5Fwrite%5Fprobe", "", true)
	if !slices.Equal(got, []string{"agent_ua_artex", Header, "agent_probe_artex"}) {
		t.Fatal(got)
	}
	if got := Detect("", "", "", "id=notexist-xyz", false); !slices.Equal(got, []string{"agent_probe_unknown"}) {
		t.Fatal("generic probe attributed", got)
	}
	if got := Detect("", "/HexStrikeXssTest123", "", "", false); !slices.Equal(got, []string{"agent_probe_hexstrike"}) {
		t.Fatal(got)
	}
	if got := Detect("Cartex ARTEX", "", "", "", false); !slices.Equal(got, []string{"agent_ua_artex"}) {
		t.Fatal(got)
	}
}
