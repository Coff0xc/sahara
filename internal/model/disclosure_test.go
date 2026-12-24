package model

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestDisclosureScope(t *testing.T) {
	d := Disclosure{"id-1", "pl-1", strings.Repeat("a", 32), KeySchemeDerived}
	base := Observation{EventID: uuid.New(), SensorID: "edge-01-http", SessionKey: strings.Repeat("b", 64),
		PeerRef: strings.Repeat("a", 24), Transport: "http", Method: "GET", Target: "config", Evidence: "sealed", Disclosures: []Disclosure{d}}
	if err := base.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*Observation){
		func(o *Observation) { o.Method = "HEAD" },
		func(o *Observation) { o.Passive = true },
		func(o *Observation) { o.Target = "root" },
		func(o *Observation) { o.Evidence = "" },
		func(o *Observation) { o.Disclosures = []Disclosure{d, d} },
		func(o *Observation) {
			o.CredentialID, o.PlacementID, o.CorrelationKey, o.KeyScheme = d.CredentialID, d.PlacementID, strings.Repeat("b", 32), d.KeyScheme
		},
	} {
		copy := base
		change(&copy)
		if err := copy.Validate(); err == nil {
			t.Fatal("invalid disclosure accepted")
		}
	}
}
