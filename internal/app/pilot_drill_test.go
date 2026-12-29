package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"testing"
)

func TestPilotLocalRecoveryDrill(t *testing.T) {
	for _, mode := range []string{"backup", "replica"} {
		t.Run(mode, func(t *testing.T) {
			args := []string{"pilot", "drill", "--mode", mode, "--writes", "12", "--workers", "3"}
			var out bytes.Buffer
			var d localDrill
			if err := Run(t.Context(), args, &out, io.Discard); err != nil {
				t.Fatalf("drill: %v %s", err, out.String())
			}
			if err := json.Unmarshal(out.Bytes(), &d); err != nil {
				t.Fatal(err)
			}
			if d.Mode != mode || d.Recovery.Acknowledged != 12 || d.Recovery.Recovered == nil || *d.Recovery.Recovered != 12 || d.Recovery.RecoveryMS <= 0 || d.Recovery.Rollback != "pass" || d.Rate <= 0 || d.P95 <= 0 || d.Lost != 0 || d.ReleaseApproved || len(d.Directions) != 2 || len(d.Candidate) != 64 {
				t.Fatalf("%+v", d)
			}
			for i, b := range d.Directions {
				if b.To != i || b.From != 1-i || b.Crossed == nil || *b.Crossed != 0 {
					t.Fatalf("%+v", b)
				}
			}
		})
	}
	var out bytes.Buffer
	err := Run(t.Context(), []string{"pilot", "drill", "--writes", "4", "--min-writes-per-second", "1000000000"}, &out, io.Discard)
	if !errors.Is(err, errPilotReport) || !bytes.Contains(out.Bytes(), []byte("write_rate_budget")) {
		t.Fatal(err, out.String())
	}
}
