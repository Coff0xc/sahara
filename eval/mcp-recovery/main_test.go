package main

import "testing"

func TestSyntheticMCPRecovery(t *testing.T) {
	t.Setenv("TRAP_AIDECOY_GATEWAY", "")
	if err := run(false); err != nil {
		t.Fatal(err)
	}
}
