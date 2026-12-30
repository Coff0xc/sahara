package atomicview

import (
	"strings"
	"testing"
)

func TestPageLayoutStrict(t *testing.T) {
	const example = `{"version":1,"authorized":true,"synthetic":true,"resource":"factory-production-output","palette":"teal","gap":8,"view":"list","blocks":[{"slot":"toolbar","span":3},{"slot":"title","span":9},{"slot":"summary","span":12},{"slot":"filters","span":8},{"slot":"history","span":4},{"slot":"board","span":12}]}`
	if _, err := ParsePage([]byte(example)); err != nil {
		t.Fatal(err)
	}
	for _, change := range [][2]string{
		{`"version":1`, `"version":0,"version":1`}, {`"version"`, `"VERSION"`},
		{`"authorized":true`, `"authorized":false`}, {`"synthetic":true`, `"synthetic":false`},
		{`"gap":8`, `"gap":0`}, {`"teal"`, `"teal other"`}, {`"list"`, `"other"`},
		{`"history"`, `"summary"`}, {`"span":3`, `"span":13`}, {`"span":8`, `"span":2`},
		{`"board"`, `"other"`}, {`"span":9`, `"span":9,"label":"text"`},
		{`"factory-production-output"`, `"../other"`}, {`"span":3`, `"span":null`},
	} {
		if _, err := ParsePage([]byte(strings.Replace(example, change[0], change[1], 1))); err == nil {
			t.Fatalf("accepted %v", change)
		}
	}
}
