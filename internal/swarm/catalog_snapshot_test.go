package swarm

import (
	"fmt"
	"slices"
	"testing"
)

func TestCatalogSnapshotPinnedPages(t *testing.T) {
	visible := make([]Capability, 781)
	for i := range visible {
		visible[i] = Capability{Service: Service{ID: fmt.Sprintf("entry-%04d", i*3+1)}}
	}
	if _, err := NewCatalogSnapshot(visible, 4821); err == nil {
		t.Fatal("accepted an unrelated total")
	}
	slices.Reverse(visible)
	snap, err := NewCatalogSnapshot(visible, 781)
	if err != nil {
		t.Fatal(err)
	}
	before := snap.Digest()
	seen := 0
	for page := 1; page <= 8; page++ {
		got, err := snap.Page("", "", seen, 100)
		expected := 100
		if page == 8 {
			expected = 81
		}
		if err != nil || got.Count != expected || len(got.Items) != expected || got.Total != 781 || got.Matched != 781 {
			t.Fatalf("page %d: %v count=%d total=%d", page, err, got.Count, got.Total)
		}
		for _, item := range got.Items {
			if item.ID != fmt.Sprintf("entry-%04d", seen*3+1) {
				t.Fatalf("unexpected sort or missing record %d: %q", seen, item.ID)
			}
			seen++
		}
		if page == 3 {
			visible = append(visible, Capability{Service: Service{ID: "entry-0002"}})
			next, err := NewCatalogSnapshot(visible, 782)
			if err != nil {
				t.Fatal(err)
			}
			p, err := next.Page("", "", 0, 100)
			if err != nil || p.Total != 782 || p.Matched != 782 || next.Digest() == before || p.Items[1].ID != "entry-0002" {
				t.Fatal("new snapshot did not include inserted record")
			}
			visible[0].ID = "replaced"
		}
	}
	if seen != 781 || snap.Digest() != before {
		t.Fatal("first snapshot changed")
	}
}

func TestCatalogSnapshotSearchAndDetail(t *testing.T) {
	first := Capability{Service: Service{ID: "doc-v1", Group: "g1", ZH: "审批表", Body: "v1"}}
	second := Capability{Service: Service{ID: "doc-v2", Group: "g2", ZH: "审批表", Body: "v2"}}
	if _, err := NewCatalogSnapshot([]Capability{first, first}, 2); err == nil {
		t.Fatal("duplicate ID admitted")
	}
	index, err := NewCatalogSnapshot([]Capability{second, first}, 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		q, group string
		want     []string
	}{
		{"DOC-V1", "", []string{"doc-v1"}},
		{"审批表", "", []string{"doc-v1", "doc-v2"}},
		{"审批表", "g2", []string{"doc-v2"}},
		{"不存在", "", nil},
	} {
		p, err := index.Page(tc.q, tc.group, 0, 10)
		if err != nil || p.Total != 2 || p.Count != len(tc.want) || p.Matched != len(tc.want) || len(p.Items) != len(tc.want) {
			t.Fatalf("query %q: %v, %+v", tc.q, err, p)
		}
		for i, id := range tc.want {
			item, ok := index.Detail(id)
			if !ok || p.Items[i] != item || item.Body != "" {
				t.Fatal("detail drift or leaked body", id)
			}
		}
	}
	limited, err := NewCatalogSnapshot([]Capability{first}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := limited.Detail(second.ID); ok {
		t.Fatal("hidden item returned by detail")
	}
	if p, err := limited.Page("审批表", "", 0, 5); err != nil || p.Total != 1 || p.Matched != 1 {
		t.Fatal("hidden item included in visible counts")
	}
	first.Body = "v1-corrected"
	revised, err := NewCatalogSnapshot([]Capability{first, second}, 2)
	if err != nil || revised.Digest() == index.Digest() {
		t.Fatal("source revision did not change the snapshot")
	}
}
