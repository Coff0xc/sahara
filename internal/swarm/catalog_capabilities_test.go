package swarm

import (
	"slices"
	"testing"
)

func TestCatalogCapabilitiesIsolation(t *testing.T) {
	want := buildCapabilities()
	items := Capabilities()
	if len(items) == 0 || !slices.Equal(items, want) {
		t.Fatal("cached capabilities differ from the initialized catalog")
	}
	items[0].ID = "changed"
	items[len(items)-1].SceneGroup = "changed"
	clear(items)
	if !slices.Equal(Capabilities(), want) || !slices.Equal(buildCapabilities(), want) {
		t.Fatal("caller changes leaked into the cached capabilities or catalog")
	}
}

func BenchmarkCatalogCapabilities(b *testing.B) {
	for _, tc := range []struct {
		name string
		list func() []Capability
	}{
		{"rebuild", buildCapabilities},
		{"cached", Capabilities},
	} {
		b.Run(tc.name, func(b *testing.B) {
			_ = tc.list()
			b.ReportAllocs()
			for b.Loop() {
				_ = tc.list()
			}
		})
	}
}
