package main

import "testing"

func TestJobWireControls(t *testing.T) {
	t.Setenv("TRAP_AIDECOY_GATEWAY", "")
	if err := run(false, false); err != nil {
		t.Fatal(err)
	}
}
