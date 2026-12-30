package sensor

import (
	"reflect"
	"testing"

	"github.com/Coff0xc/sahara/internal/bizsim"
	"github.com/Coff0xc/sahara/internal/swarm"
)

func TestIndustryVisibility(t *testing.T) {
	rt := newSensorFixture(t, true, 60).runtime
	const source = "hospitality-room-inventory"
	const alias = "hospitality-housekeeping"
	const target = "hospitality-linen-inventory"
	row := bizsim.Record{Resource: target, ID: "LINK-local", Revision: 2, State: "sorted", Fields: map[string]string{
		"source_resource": source, "source_id": "BIZ-source", "dispatch_ref": "local-ref", "processed": "2",
	}}
	original := bizsim.Result{Status: 200, Replayed: true, Record: &row, Records: []bizsim.Record{row}, History: []bizsim.Event{{Record: row}}}
	for step, ids := range [][]string{{target}, {target, alias}, {target, source}, {target, "production-backlog"}} {
		rt.swarm.apply(&swarm.Program{Generation: 1, Revision: step + 1, Services: ids}, rt.now())
		wantSource := step == 1 || step == 2
		reply := original
		rt.restrictIndustrySources(target, &reply)
		grant := rt.mcpPublication()
		mcp := grant.visibleRecord(row)
		for _, record := range []bizsim.Record{*reply.Record, reply.Records[0], reply.History[0].Record, mcp} {
			if !reflect.DeepEqual(record, mcp) || record.ID != row.ID || record.Fields["processed"] != "2" || record.Fields["dispatch_ref"] != "local-ref" {
				t.Fatal("inconsistent or missing destination facts")
			}
			if (record.Fields["source_resource"] != "") != wantSource || (record.Fields["source_id"] != "") != wantSource {
				t.Fatalf("step %d: visibility does not follow the source grant", step)
			}
		}
		if original.Record.Fields["source_id"] != "BIZ-source" || original.Records[0].Fields["source_resource"] != source || original.History[0].Record.Fields["source_id"] != "BIZ-source" {
			t.Fatal("reply projection modified the journal")
		}
	}
}
