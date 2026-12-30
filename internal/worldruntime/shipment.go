package worldruntime

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/Coff0xc/sahara/internal/world"
)

// OpenShipmentApplication uses the same local ledger for readiness, history
// prefix checks and the normal business listener.
func OpenShipmentApplication(ctx context.Context, directory string) (Application, error) {
	ledger, err := world.OpenShipment(ctx, directory)
	if err != nil {
		return Application{}, err
	}
	return Application{
		Close:  ledger.Close,
		Listen: func(bind string) (*world.LedgerHTTPServer, error) { return world.ListenShipmentHTTP(ledger, bind) },
		VerifyAuditor: func(ctx context.Context, cred world.LedgerCredential) (world.LedgerVerification, error) {
			state, err := ledger.Snapshot(ctx, cred)
			if err != nil {
				return world.LedgerVerification{}, err
			}
			if !slices.ContainsFunc(state.Actors, func(a world.LedgerActor) bool { return a.ID == cred.Actor && a.Active && a.Role == world.LedgerAuditor }) {
				return world.LedgerVerification{}, world.ErrLedgerPermission
			}
			return ledger.Verify(ctx, cred)
		},
		VerifyPrefix: func(ctx context.Context, cred world.LedgerCredential, previous world.LedgerVerification) error {
			events, err := ledger.History(ctx, cred, max(0, previous.Revision-1), 1)
			if err != nil {
				return err
			}
			raw, err := json.Marshal(events)
			if err != nil {
				return err
			}
			return VerifyHistoryPrefix(previous, raw)
		},
	}, nil
}
