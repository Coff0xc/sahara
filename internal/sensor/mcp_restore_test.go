package sensor

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/restore"
)

func TestRestoreToolContracts(t *testing.T) {
	base, extended := toolCatalog(false), toolCatalog(true)
	if len(base) != 4 || len(extended) != 7 {
		t.Fatal("unexpected tools")
	}
	for _, tool := range extended {
		name := tool["name"].(string)
		if tool["annotations"].(map[string]any)["readOnlyHint"] == (name == "apply_restore") {
			t.Fatal("incorrect tool boundary", name)
		}
	}
	ref := strings.Repeat("1", 32)
	for _, test := range []struct {
		target model.Target
		args   string
		ok     bool
	}{
		{restore.Points, `{}`, true}, {restore.Points, `{"extra":0}`, false},
		{restore.Preview, `{"snapshot_id":"` + ref + `","replay_segments":10}`, true},
		{restore.Preview, `{"snapshot_id":"` + ref + `","replay_segments":null}`, false},
		{restore.Preview, `{"snapshot_id":"` + ref + `","replay_segments":1.5}`, false},
		{restore.Preview, `{"snapshot_id":"` + ref + `","replay_segments":65536}`, false},
		{restore.Apply, `{"plan_id":"` + ref + `"}`, true},
		{restore.Apply, `{"plan_id":"` + ref + `","confirm":true}`, false},
		{restore.Apply, `{"plan_id":null}`, false},
	} {
		var args map[string]json.RawMessage
		if err := json.Unmarshal([]byte(test.args), &args); err != nil {
			t.Fatal(err)
		}
		got, ok := restoreArguments(test.target, args)
		if ok != test.ok || (ok && !got.ValidFor(string(test.target))) {
			t.Fatal("bad arguments", test.args)
		}
		raw, _ := json.Marshal(got)
		if strings.Contains(string(raw), ref) {
			t.Fatal("raw reference forwarded")
		}
	}
}
