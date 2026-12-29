package app

import (
	"context"
	"encoding/json"
	"flag"
	"io"
	"strings"

	"github.com/Coff0xc/sahara/internal/pilot"
)

func runPilotMeasure(ctx context.Context, args []string, out, stderr io.Writer) error {
	f := flag.NewFlagSet("pilot measure", flag.ContinueOnError)
	f.SetOutput(stderr)
	path := f.String("plan", "", "approved plan file")
	pin := f.String("plan-sha256", "", "trusted plan digest")
	records := f.String("records", "", "redacted daily evidence file")
	if f.Parse(args) != nil || f.NArg() != 0 || !proofDigest(*pin) || !strings.HasSuffix(*path, ".pilot.json") || !strings.HasSuffix(*records, ".pilot.json") {
		return errPilotArgs
	}
	raw, err := readUpdateFile(*path, pilot.MaxLineBytes)
	if err != nil {
		return errPilotPath
	}
	p, err := pilot.Open(raw, *pin)
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	raw, err = readUpdateFile(*records, 8<<20)
	if err != nil {
		return errPilotPath
	}
	var e pilot.DailyEvidence
	if !decodeFleetJSON(raw, &e) {
		return pilot.ErrPolicy
	}
	m, err := e.Measure(p, *pin, pilot.Digest(raw))
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(m)
}
