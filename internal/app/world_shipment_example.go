package app

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"path/filepath"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/study"
	"github.com/Coff0xc/sahara/internal/world"
)

// Use the runtime's worlds/<id> layout even when operating offline. No
// listener is started and no actor secret is included in the CLI output.
func createShipmentExample(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("world shipment example", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dir := flags.String("dir", "", "new private local instance directory containing state, actor files and commands")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	base, err := filepath.Abs(*dir)
	if err != nil || flags.NArg() != 0 || *dir == "" || !localSelfTestVolume(base) {
		return errors.New("world shipment example requires --dir NEW_LOCAL_DIR")
	}
	if err := privatefile.Mkdir(base); err != nil {
		return err
	}
	if err := privatefile.CheckDirectory(base); err != nil {
		return err
	}
	write := func(name string, value any) error {
		raw, err := json.MarshalIndent(value, "", "  ")
		if err != nil {
			return err
		}
		return privatefile.WriteExclusive(filepath.Join(base, name+".json"), raw)
	}
	var id [8]byte
	if _, err := rand.Read(id[:]); err != nil {
		return err
	}
	spec, steps := study.ShipmentExample("world-shipment-" + hex.EncodeToString(id[:]))
	if err := write("spec", spec); err != nil {
		return err
	}
	tokens := map[string]string{}
	var auditor world.LedgerCredential
	for _, actor := range spec.Actors {
		var raw [32]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return err
		}
		cred := world.LedgerCredential{Actor: actor.ID, Token: base64.RawURLEncoding.EncodeToString(raw[:])}
		tokens[actor.ID] = cred.Token
		if actor.Role == world.LedgerAuditor {
			auditor = cred
		}
		if err := write(string(actor.Role), cred); err != nil {
			return err
		}
	}
	type stepFiles struct {
		Credential string `json:"credential"`
		Command    string `json:"command"`
	}
	var files []stepFiles
	for _, step := range steps {
		if err := write(step.Command.Action, step.Command); err != nil {
			return err
		}
		files = append(files, stepFiles{string(step.Role) + ".json", step.Command.Action + ".json"})
	}
	state := filepath.Join(base, "state")
	ledger, err := world.CreateShipment(ctx, state, spec, tokens)
	if err != nil {
		return err
	}
	defer ledger.Close()
	proof, err := ledger.Verify(ctx, auditor)
	if err != nil {
		return err
	}
	return writeLedgerResult(stdout, struct {
		ResourceID   string                   `json:"resource_id"`
		StateDir     string                   `json:"state_dir"`
		Verification world.LedgerVerification `json:"verification"`
		Steps        []stepFiles              `json:"apply_in_order"`
	}{study.ShipmentResourceID, state, proof, files})
}
