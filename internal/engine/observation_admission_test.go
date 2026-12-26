package engine

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/persona"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

func TestPairedObservationChecksIdentityAndReplayBeforeCapacity(t *testing.T) {
	ctx := t.Context()
	db, err := store.OpenWriter(ctx, filepath.Join(t.TempDir(), "control.db"), strings.Repeat("z", 48), filepath.Join(t.TempDir(), "replica.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO nodes(id,label,token_hash,persona_seed,version,created) VALUES('edge-test','test','fixture','seed',1,0)")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	connection := model.Observation{
		EventID: uuid.New(), SensorID: "edge-test-ssh", SessionKey: strings.Repeat("b", 64),
		PeerRef: strings.Repeat("c", 24), Transport: "ssh", Target: "ssh_connection", Method: "SSH",
		Signals: []model.Signal{}, Evidence: "synthetic",
		Lifecycle: &model.SSHLifecycle{ConnectionID: uuid.NewString(), Stage: "connected"},
	}
	if err := db.RecordSSHLifecycle(ctx, "edge-test", strings.Repeat("a", 32), connection, 1, 2); err != nil {
		t.Fatal(err)
	}
	engine := Engine{Store: db, MaxEvents: 1, Persona: persona.FromSeed(strings.Repeat("a", 64), 2222, 8080)}
	obs := model.Observation{
		EventID: uuid.New(), SensorID: "edge-test-http", SessionKey: strings.Repeat("1", 64),
		PeerRef: strings.Repeat("2", 24), Transport: "http", Target: "root", Method: "GET",
		Signals: []model.Signal{}, Respond: true,
	}
	first, err := engine.Interact(ctx, obs, "")
	if err != nil {
		t.Fatal(err)
	}
	if repeated, err := engine.Interact(ctx, obs, ""); err != nil || repeated != first {
		t.Fatalf("full store did not return original reply: %v", err)
	}
	obs.Target = "config"
	if _, err := engine.Interact(ctx, obs, ""); !errors.Is(err, ErrDuplicateContent) {
		t.Fatalf("capacity masked a content conflict: %v", err)
	}
	obs.EventID = connection.EventID
	if _, err := engine.Interact(ctx, obs, ""); !errors.Is(err, ErrConflict) {
		t.Fatalf("capacity masked a lifecycle collision: %v", err)
	}
	obs.EventID = uuid.New()
	if _, err := engine.Interact(ctx, obs, ""); !errors.Is(err, ErrCapacity) {
		t.Fatalf("unexpected admission on a full store: %v", err)
	}
}
