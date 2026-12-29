package enterprise

import (
	"strings"
	"testing"
)

func TestDirectoryIsolation(t *testing.T) {
	a, _ := ParseBinding("one/east/store/resident")
	b, _ := ParseBinding("two/east/store/resident")
	for _, invalid := range []string{"", "one/east", "one/../store/resident", "one/east//resident"} {
		if _, err := ParseBinding(invalid); err == nil {
			t.Fatal(invalid)
		}
	}
	live := []Registration{{ID: "node-1", Label: "N", Generation: 1, Services: []string{"a", "b"}}}
	c := DirectoryChange{Operation: "add", Approval: "lab", Assignments: []Assignment{{Node: "node-1", Zone: "dmz", Generation: 1}}}
	first, err := Project(a, Directory{}, 0, live, &c)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Project(b, Directory{}, 0, live, &c)
	if err != nil || first.Nodes[0].Instances[0].ID == second.Nodes[0].Instances[0].ID {
		t.Fatal(err)
	}
	if _, err = first.Resolve(b, "node-1", 1); err != ErrScope {
		t.Fatal(err)
	}
	if _, err = first.Resolve(a, "node-1", 2); err != ErrScope {
		t.Fatal(err)
	}
	if _, err = first.Resolve(a, "node-1", 1); err != nil {
		t.Fatal(err)
	}
	live[0].Generation++
	v, err := Project(a, first.Directory, 0, live, nil)
	if err != nil || v.Nodes[0].Zone != "" {
		t.Fatal(v, err)
	}
	c.Expected = 1
	if _, err = Project(a, first.Directory, 0, live, &c); err != ErrRevision {
		t.Fatal(err)
	}
	c.Assignments[0].Node = "unknown"
	if _, err = Project(a, first.Directory, 0, live, &c); err != ErrRevision {
		t.Fatal(err)
	}
	if Decode(strings.NewReader(`{"assignments":[{"parent":"cycle"}]}`), &c) == nil {
		t.Fatal("arbitrary parents accepted")
	}
}

func BenchmarkInventory(b *testing.B) {
	binding, _ := ParseBinding("acme/east/factory/zone")
	live := []Registration{{ID: "node-1", Label: "N", Generation: 1, Services: []string{"erp", "crm"}}}
	for b.Loop() {
		if _, err := Project(binding, Directory{}, 0, live, nil); err != nil {
			b.Fatal(err)
		}
	}
}
