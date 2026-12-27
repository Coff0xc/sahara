package lureproto

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/Coff0xc/sahara/internal/model"
)

func TestProtocolHealthLocalSnapshot(t *testing.T) {
	s := &Server{stop: make(chan struct{}), stats: map[string]*ProtocolStats{
		"mysql":  {Accepted: 5, Active: 1, Commands: 4, Malformed: 1, Recorded: 1, Queued: 2, RecordErrors: 1, Refused: 1},
		"telnet": {Accepted: 2, Commands: 7, Negotiations: 2, Status: 1, List: 2, Help: 1, Show: 1, Version: 1, Quit: 1},
		"status": {Accepted: 3, Commands: 5, Next: 1, Phase: 1, Prev: 1, Boundary: 1, Refused: 1, Quit: 1},
	}}
	page, err := parseStatusTemplate([]byte(sampleStatusV2))
	if err != nil {
		t.Fatal(err)
	}
	s.status = page
	h := model.ProtocolHealth{Version: 1, MCP: model.MCPHealth{Counters: map[string]uint64{}}, Services: s.ProtocolServices()}
	if !h.Valid() {
		t.Fatal("invalid service snapshot")
	}
	mysql := h.Services[2]
	if mysql.Protocol != "mysql" || mysql.Recorded != 1 || mysql.Queued != 2 || mysql.RecordErrors != 1 || mysql.Commands != 4 || mysql.Catalog || mysql.Navigation || !mysql.LoginRecords {
		t.Fatal("bad login projection")
	}
	if h.Services[0].Enabled || h.Services[4].Negotiations != 2 || !h.Services[4].Navigation || h.Services[5].Phase != 1 || h.Services[5].Boundary != 1 {
		t.Fatal("bad catalog projection")
	}
	data, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{page.Service, page.Schema, page.summary.SHA256, page.Components[0].Name} {
		if strings.Contains(string(data), private) {
			t.Fatal("template information reached the wire")
		}
	}
	h.Services[2].Recorded = 123456
	if s.ProtocolServices()[2].Recorded != 1 {
		t.Fatal("non-isolated snapshot")
	}
	s.stats["custom"] = &ProtocolStats{}
	if s.ProtocolServices() != nil {
		t.Fatal("unexpected local listener accepted")
	}
	delete(s.stats, "custom")
	close(s.stop)
	if s.ProtocolServices() != nil {
		t.Fatal("closed listener reporting")
	}
}

func TestProtocolHealthConcurrentSnapshot(t *testing.T) {
	s := &Server{stop: make(chan struct{}), stats: map[string]*ProtocolStats{"redis": {}}}
	c := session{server: s, kind: "redis"}
	var wg sync.WaitGroup
	wg.Go(func() {
		for range 500 {
			c.count(func(p *ProtocolStats) { p.Accepted++; p.Commands += 2; p.Queued++ })
		}
	})
	for range 500 {
		row := s.ProtocolServices()[0]
		if row.Commands != 2*row.Accepted || row.Queued != row.Accepted {
			t.Fatal("inconsistent service snapshot")
		}
	}
	wg.Wait()
}
