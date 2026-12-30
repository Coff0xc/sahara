package app

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/world"
)

func TestWorldMaintenanceCLI(t *testing.T) {
	root, err := privatefile.MkdirTemp(t.TempDir(), "maintenance-cli-")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "state")
	write := func(name string, value any) string {
		t.Helper()
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(root, name)
		if err := privatefile.WriteExclusive(path, raw); err != nil {
			t.Fatal(err)
		}
		return path
	}
	spec := world.MaintenanceSpec{Version: world.MaintenanceVersion, WorldID: "world-cli-facility", Site: "synthetic-facility", Clock: 1800000000,
		Assets: []world.MaintenanceAssetSpec{{ID: "asset-room", Trade: "facility", InspectionInterval: 86400}}}
	tokens, credentials := map[string]string{}, map[string]string{}
	for i, role := range []world.LedgerRole{"requester", "planner", "technician", "verifier", world.LedgerScheduler, world.LedgerAdmin, world.LedgerAuditor} {
		id := "actor-" + string(role)
		actor := world.MaintenanceActorSpec{LedgerActorSpec: world.LedgerActorSpec{ID: id, Role: role}}
		if role == "technician" {
			actor.Trade = "facility"
		}
		spec.Actors = append(spec.Actors, actor)
		token := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{byte(i + 1)}, 32))
		tokens[id] = token
		credentials[string(role)] = write(id+".json", world.LedgerCredential{Actor: id, Token: token})
	}
	invoke := func(want error, args ...string) []byte {
		t.Helper()
		var out, diag bytes.Buffer
		err := Run(t.Context(), append([]string{"world", "maintenance"}, args...), &out, &diag)
		if !errors.Is(err, want) {
			t.Fatalf("%v: %v %s", args, err, diag.String())
		}
		if want != nil && out.Len() != 0 {
			t.Fatal("rejected command returned output")
		}
		for _, token := range tokens {
			if bytes.Contains(out.Bytes(), []byte(token)) || bytes.Contains(diag.Bytes(), []byte(token)) {
				t.Fatal("credential leaked")
			}
		}
		return out.Bytes()
	}
	specPath, tokensPath := write("spec.json", spec), write("tokens.json", tokens)
	badSpec, _ := json.Marshal(spec)
	badSpec = bytes.Replace(badSpec, []byte(`"inspection_interval_seconds"`), []byte(`"Inspection_Interval_Seconds"`), 1)
	badSpecPath := filepath.Join(root, "bad-spec.json")
	if err := privatefile.WriteExclusive(badSpecPath, badSpec); err != nil {
		t.Fatal(err)
	}
	invoke(world.ErrLedgerRule, "init", "--state-dir", dir, "--spec", badSpecPath, "--tokens", tokensPath)
	var verification world.LedgerVerification
	if err := json.Unmarshal(invoke(nil, "init", "--state-dir", dir, "--spec", specPath, "--tokens", tokensPath), &verification); err != nil || verification.Events != 0 {
		t.Fatal("invalid initialization")
	}
	command := world.MaintenanceCommand{ID: "cmd-cli", Action: world.MaintenanceRequest, TicketID: "ticket-cli", Kind: world.MaintenanceCorrective, AssetID: "asset-room", Minutes: 5, Deadline: spec.Clock + 3600}
	commandPath := write("command.json", command)
	invoke(world.ErrLedgerPermission, "apply", "--state-dir", dir, "--credential", credentials["planner"], "--command", commandPath)
	var preview world.MaintenancePreview
	if err := json.Unmarshal(invoke(nil, "preview", "--state-dir", dir, "--credential", credentials["requester"], "--command", commandPath), &preview); err != nil || preview.NextState.Assets[0].Serviceable || preview.NextState.Revision != 1 {
		t.Fatal("preview did not project corrective state")
	}
	var state world.MaintenanceState
	if err := json.Unmarshal(invoke(nil, "snapshot", "--state-dir", dir, "--credential", credentials["auditor"]), &state); err != nil || state.Revision != 0 || !state.Assets[0].Serviceable {
		t.Fatal("preview or denied command wrote state")
	}
	var event world.MaintenanceEvent
	first := invoke(nil, "apply", "--state-dir", dir, "--credential", credentials["requester"], "--command", commandPath)
	if err := json.Unmarshal(first, &event); err != nil || event.AfterSHA256 != preview.AfterSHA256 {
		t.Fatal("apply differs from preview")
	}
	if replay := invoke(nil, "apply", "--state-dir", dir, "--credential", credentials["requester"], "--command", commandPath); !bytes.Equal(replay, first) {
		t.Fatal("replay changed receipt")
	}
	badCredential := write("bad-credential.json", map[string]string{"Actor": "actor-requester", "token": tokens["actor-requester"]})
	invoke(world.ErrLedgerRule, "snapshot", "--state-dir", dir, "--credential", badCredential)
	if err := json.Unmarshal(invoke(nil, "verify", "--state-dir", dir, "--credential", credentials["auditor"]), &verification); err != nil || verification.Events != 1 || verification.HeadSHA256 != event.SHA256 {
		t.Fatal("actual history was not rebuilt")
	}
}
