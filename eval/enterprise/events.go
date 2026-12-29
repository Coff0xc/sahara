package main

import (
	"bufio"
	"encoding/json"
	"io"

	"github.com/Coff0xc/sahara/internal/enterprise"
)

// The complete flag is emitted only after a successful read to EOF. An
// interrupted run is replayed from the beginning against a fresh ledger.
func runEvents(args []string, in io.Reader, out io.Writer) int {
	if len(args) != 2 {
		return 2
	}
	b, err := enterprise.ParseBinding(args[0])
	scope := enterprise.EventScope{Binding: b, Lineage: args[1]}
	if err != nil || !scope.Valid() {
		return 2
	}
	ledger := enterprise.NewEventLedger(100000)
	enc := json.NewEncoder(out)
	lines := bufio.NewScanner(in)
	lines.Buffer(make([]byte, 64<<10), (1<<20)+2)
	seen := false
	for lines.Scan() {
		receipt, err := ledger.Replay(scope, lines.Bytes())
		if err != nil || enc.Encode(receipt) != nil {
			return 2
		}
		seen = true
	}
	if lines.Err() != nil || !seen {
		return 2
	}
	counts := ledger.Counts()
	if enc.Encode(map[string]any{"format": "sahara-event-replay-v2", "complete": true, "scope": scope, "counts": counts}) != nil {
		return 2
	}
	if counts.Quarantined > 0 {
		return 1
	}
	return 0
}
