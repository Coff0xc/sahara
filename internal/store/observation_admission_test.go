package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestObservationAdmissionUsesCurrentSavepoint(t *testing.T) {
	for _, mode := range []string{"single", "paired"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			var secondary string
			if mode == "paired" {
				secondary = filepath.Join(t.TempDir(), "replica.db")
			}
			s, err := OpenWriter(ctx, filepath.Join(t.TempDir(), "control.db"), strings.Repeat("a", 48), secondary)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			rollback := errors.New("rollback counter removal")
			err = s.Write(ctx, func(tx *sql.Tx) error {
				checkNew := func(id string, want int) {
					t.Helper()
					got, err := s.ObservationAdmissionTx(ctx, tx, id)
					if err != nil || got.Lifecycle || got.Previous != nil || got.Count != want {
						t.Fatalf("new event count %d, want %d: %v", got.Count, want, err)
					}
				}
				checkNew("one", 0)
				if err := s.SaveSession(ctx, tx, Session{ID: "session", SensorID: "http", SessionKey: "test", Steps: 1}); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, "SAVEPOINT admission"); err != nil {
					return err
				}
				event := Event{ID: "one", SessionID: "session", Seq: 1, Response: []byte("{}")}
				if err := s.InsertEvent(ctx, tx, event, "fingerprint", "", "", ""); err != nil {
					return err
				}
				checkNew("two", 1)
				got, err := s.ObservationAdmissionTx(ctx, tx, "one")
				if err != nil || got.Lifecycle || got.Previous == nil || got.Previous.Fingerprint != "fingerprint" ||
					got.Previous.SessionKey != "test" || string(got.Previous.Response) != "{}" {
					t.Fatalf("earlier event not visible within group: %v", err)
				}
				if _, err := tx.ExecContext(ctx, "ROLLBACK TO admission; RELEASE admission"); err != nil {
					return err
				}
				checkNew("one", 0)
				if _, err := tx.ExecContext(ctx, "DELETE FROM center_counts WHERE kind='total' AND name='events'"); err != nil {
					return err
				}
				if _, err := s.ObservationAdmissionTx(ctx, tx, "one"); !errors.Is(err, sql.ErrNoRows) {
					t.Fatalf("missing event count allowed admission: %v", err)
				}
				return rollback
			})
			if !errors.Is(err, rollback) {
				t.Fatal(err)
			}
		})
	}
}
