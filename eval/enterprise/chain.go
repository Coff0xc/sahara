package main

import (
	"encoding/json"
	"io"

	"github.com/Coff0xc/sahara/internal/enterprise"
)

// All data is local. The reviewed package digest comes from the operator,
// independently of the evidence stream. Ignore no calendar loading errors.
func runChain(args []string, in io.Reader, out io.Writer) int {
	if len(args) != 3 {
		return 2
	}
	b, err := enterprise.ParseBinding(args[0])
	if err != nil {
		return 2
	}
	var batch enterprise.ReviewBatch
	if enterprise.Decode(in, &batch) != nil || batch.Package != args[2] {
		return 2
	}
	p, err := enterprise.LoadCalendar(args[1], b)
	if err != nil || p.SHA256 != args[2] {
		return 2
	}
	result, err := enterprise.ReviewChain(b, p, batch)
	if err != nil || json.NewEncoder(out).Encode(result) != nil {
		return 2
	}
	if result.Unresolved != 0 || len(result.Rows) == 0 {
		return 1
	}
	return 0
}
