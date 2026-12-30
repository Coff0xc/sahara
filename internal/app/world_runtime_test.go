package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/storage"
	"github.com/Coff0xc/sahara/internal/study"
	"github.com/Coff0xc/sahara/internal/world"
	"github.com/Coff0xc/sahara/internal/worldruntime"
)

func runtimeTokens(t *testing.T, roles []world.LedgerRole) ([]world.LedgerActorSpec, map[string]string) {
	t.Helper()
	var actors []world.LedgerActorSpec
	tokens := map[string]string{}
	for _, role := range roles {
		id := "actor-" + string(role)
		actors = append(actors, world.LedgerActorSpec{ID: id, Role: role})
		var raw [32]byte
		if _, err := rand.Read(raw[:]); err != nil {
			t.Fatal(err)
		}
		tokens[id] = base64.RawURLEncoding.EncodeToString(raw[:])
	}
	return actors, tokens
}

func TestWorldResourceRuntimeLifecycle(t *testing.T) {
	parent, err := privatefile.MkdirTemp(t.TempDir(), "runtime-")
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(parent, "controller")
	call := func(args ...string) ([]byte, error) {
		t.Helper()
		var out bytes.Buffer
		arguments := append([]string{"world", "resource", "runtime"}, args...)
		err := Run(t.Context(), arguments, &out, io.Discard)
		return out.Bytes(), err
	}
	if _, err := call("init", "--root", root); err != nil {
		t.Fatal(err)
	}
	if _, err := call("init", "--root", root); err == nil {
		t.Fatal("runtime init replaced an existing root")
	}
	stateDir := func(id string) string {
		t.Helper()
		base := filepath.Join(root, "worlds", id)
		if err := privatefile.Mkdir(base); err != nil {
			t.Fatal(err)
		}
		return filepath.Join(base, "state")
	}
	writeAuditor := func(id string, token string) world.LedgerCredential {
		t.Helper()
		credential := world.LedgerCredential{Actor: "actor-auditor", Token: token}
		raw, _ := json.Marshal(credential)
		if err := privatefile.WriteExclusive(filepath.Join(root, "worlds", id, "auditor.json"), raw); err != nil {
			t.Fatal(err)
		}
		return credential
	}
	pActors, pTokens := runtimeTokens(t, []world.LedgerRole{world.LedgerBuyer, world.LedgerFinance, world.LedgerWarehouse, world.LedgerScheduler, world.LedgerAdmin, world.LedgerAuditor})
	pDir := stateDir("purchase")
	purchase, err := world.CreateLedger(t.Context(), pDir, world.LedgerSpec{Version: 1, WorldID: "world-runtime-purchase", Site: "runtime", Clock: 1800000000, BudgetCents: 2000,
		Items: []world.LedgerItemSpec{{ID: "item-paper", OnHandUnits: 10, UnitCents: 100}}, Actors: pActors}, pTokens)
	if err != nil {
		t.Fatal(err)
	}
	pAuditor := writeAuditor("purchase", pTokens["actor-auditor"])
	pProof, err := purchase.Verify(t.Context(), pAuditor)
	if err != nil || purchase.Close() != nil {
		t.Fatal("purchase fixture verification failed", err)
	}
	pAdmin := world.LedgerCredential{Actor: "actor-administrator", Token: pTokens["actor-administrator"]}
	oldArtifact := filepath.Join(root, "worlds", "purchase", "old-snapshot.sqlite")
	backup, err := world.BackupPurchaseWorld(t.Context(), pDir, oldArtifact, pAdmin)
	if err != nil || backup.Verification != pProof {
		t.Fatal("old synthetic world snapshot fixture failed", err)
	}
	bRoles, bTokens := runtimeTokens(t, []world.LedgerRole{world.BookingGuest, world.BookingReservation, world.BookingFrontdesk, world.BookingHousekeeping, world.LedgerScheduler, world.LedgerAdmin, world.LedgerAuditor})
	var bActors []world.BookingActorSpec
	for _, actor := range bRoles {
		item := world.BookingActorSpec{LedgerActorSpec: actor}
		if actor.Role == world.BookingGuest {
			item.CreditCents = 20000
		}
		bActors = append(bActors, item)
	}
	bDir := stateDir("booking")
	booking, err := world.CreateBooking(t.Context(), bDir, world.BookingSpec{Version: 1, WorldID: "world-runtime-booking", Site: "runtime", Clock: 1800000000,
		Rooms: []world.BookingRoomSpec{{ID: "room-a", Class: "standard", Capacity: 2, NightlyRateCents: 2000}}, Actors: bActors}, bTokens)
	if err != nil {
		t.Fatal(err)
	}
	bAuditor := writeAuditor("booking", bTokens["actor-auditor"])
	bProof, err := booking.Verify(t.Context(), bAuditor)
	if err != nil || booking.Close() != nil {
		t.Fatal("booking fixture verification failed", err)
	}
	registry, err := localRuntimeRegistry()
	if err != nil {
		t.Fatal(err)
	}
	plan := worldruntime.Plan{Version: 1, Generation: 1, CatalogSHA256: registry.CatalogSHA256, ExecutableSHA256: registry.ExecutableSHA256,
		ExpiresUnix: time.Now().Add(time.Minute).Unix(), MaxRunning: 1,
		Instances: []worldruntime.Instance{{ID: "purchase", ResourceID: study.PurchaseResourceID, WorldID: pProof.WorldID, GenesisSHA256: pProof.GenesisSHA256, Desired: "running", Priority: 10},
			{ID: "booking", ResourceID: study.BookingResourceID, WorldID: bProof.WorldID, GenesisSHA256: bProof.GenesisSHA256, Desired: "running", Priority: 20}}}
	apply := func(plan worldruntime.Plan, rejectBadPin bool) string {
		t.Helper()
		raw, _ := json.Marshal(plan)
		path := filepath.Join(parent, "plan-"+time.Now().Format("150405.000000000")+".json")
		if err := privatefile.WriteExclusive(path, raw); err != nil {
			t.Fatal(err)
		}
		preview, err := call("preview", "--root", root, "--plan", path)
		var prepared worldruntime.PreparedPlan
		if err != nil || json.Unmarshal(preview, &prepared) != nil || prepared.Plan.Generation != plan.Generation {
			t.Fatal("runtime review failed", err, string(preview))
		}
		if rejectBadPin {
			if _, err := call("apply", "--root", root, "--plan", path, "--sha256", strings.Repeat("0", 64)); err == nil {
				t.Fatal("runtime accepted unrelated plan pin")
			}
		}
		if _, err := call("apply", "--root", root, "--plan", path, "--sha256", prepared.SHA256); err != nil {
			t.Fatal("runtime apply failed", err)
		}
		if replay, err := call("apply", "--root", root, "--plan", path, "--sha256", prepared.SHA256); err != nil || !bytes.Contains(replay, []byte(`"applied": false`)) {
			t.Fatal("runtime apply was not idempotent", err, string(replay))
		}
		return prepared.SHA256
	}
	apply(plan, true)
	status := func() worldruntime.RuntimeStatus {
		t.Helper()
		body, err := call("status", "--root", root)
		var result worldruntime.RuntimeStatus
		if err != nil || json.Unmarshal(body, &result) != nil {
			t.Fatal("runtime status failed", err, string(body))
		}
		for _, token := range []string{pAuditor.Token, bAuditor.Token} {
			if bytes.Contains(body, []byte(token)) {
				t.Fatal("runtime status disclosed a credential")
			}
		}
		return result
	}
	find := func(s worldruntime.RuntimeStatus, id string) worldruntime.InstanceStatus {
		for _, entry := range s.Instances {
			if entry.Desired.ID == id {
				return entry
			}
		}
		return worldruntime.InstanceStatus{}
	}
	wait := func(match func(worldruntime.RuntimeStatus) bool) worldruntime.RuntimeStatus {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		for {
			S := status()
			if match(S) {
				return S
			}
			if time.Now().After(deadline) {
				t.Fatalf("runtime did not reach expected observed state: %+v", S)
			}
			time.Sleep(80 * time.Millisecond)
		}
	}
	startController := func() (context.CancelFunc, <-chan error) {
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			done <- Run(ctx, []string{"world", "resource", "runtime", "run", "--root", root}, io.Discard, io.Discard)
		}()
		t.Cleanup(func() { cancel() })
		return cancel, done
	}
	stopController := func(cancel context.CancelFunc, done <-chan error) {
		t.Helper()
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal("runtime controller exit failed", err)
			}
		case <-time.After(15 * time.Second):
			t.Fatal("runtime controller did not stop")
		}
	}
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 2 * time.Second}
	defer client.CloseIdleConnections()
	req := func(address, path string, credential world.LedgerCredential, command any) (int, []byte) {
		method, body := http.MethodGet, []byte(nil)
		if command != nil {
			method = http.MethodPost
			body, _ = json.Marshal(command)
		}
		request, err := http.NewRequestWithContext(t.Context(), method, "http://"+address+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("X-World-Actor", credential.Actor)
		request.Header.Set("Authorization", "Bearer "+credential.Token)
		if command != nil {
			request.Header.Set("Content-Type", "application/json")
		}
		response, err := client.Do(request)
		if err != nil {
			return 0, nil
		}
		defer response.Body.Close()
		raw, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		return response.StatusCode, raw
	}
	cancel, done := startController()
	first := wait(func(s worldruntime.RuntimeStatus) bool {
		return s.ControllerHeld && find(s, "booking").Effective == "ready" && find(s, "purchase").Effective == "waiting_capacity"
	})
	bookingAddress := find(first, "booking").LastObserved.Address
	if code, raw := req(bookingAddress, "/v1/verify", bAuditor, nil); code != 200 || !bytes.Contains(raw, []byte(bProof.WorldID)) {
		t.Fatal("actual booking listener did not return its world proof")
	}
	if code, _ := req(bookingAddress, "/v1/verify", pAuditor, nil); code != 403 {
		t.Fatal("different-world auditor reached booking state", code)
	}
	secondContext, secondCancel := context.WithTimeout(t.Context(), time.Second)
	defer secondCancel()
	if err := Run(secondContext, []string{"world", "resource", "runtime", "run", "--root", root}, io.Discard, io.Discard); err == nil {
		t.Fatal("second local runtime obtained the controller lock")
	}
	plan.Generation, plan.ExpiresUnix = 2, time.Now().Add(9*time.Second).Unix()
	plan.Instances[0].Priority = 90
	apply(plan, false)
	if code, _ := req(bookingAddress, "/v1/verify", bAuditor, nil); code == 200 {
		t.Fatal("old plan continued admitting new requests after the new generation committed")
	}
	second := wait(func(s worldruntime.RuntimeStatus) bool {
		return find(s, "purchase").Effective == "ready" && find(s, "booking").Effective == "waiting_capacity" && find(s, "purchase").LastObserved.Generation == 2
	})
	if code, _ := req(bookingAddress, "/v1/verify", bAuditor, nil); code == 200 {
		t.Fatal("generation change left old selected booking listener active")
	}
	pAddress := find(second, "purchase").LastObserved.Address
	command := world.LedgerCommand{ID: "cmd-runtime-draft", Action: world.LedgerDraft, ExpectedWorldRevision: 0, OrderID: "order-runtime", ItemID: "item-paper", Units: 2, Deadline: 1800003600}
	if code, _ := req(pAddress, "/v1/apply", world.LedgerCredential{Actor: "actor-buyer", Token: pTokens["actor-buyer"]}, command); code != 200 {
		t.Fatal("actual purchase command through runtime failed", code)
	}
	wait(func(s worldruntime.RuntimeStatus) bool {
		p := find(s, "purchase")
		return p.Effective == "ready" && p.LastObserved.Verification.Revision == 1
	})
	wait(func(s worldruntime.RuntimeStatus) bool {
		return find(s, "purchase").Effective == "lease_expired" && find(s, "booking").Effective == "lease_expired"
	})
	if code, _ := req(pAddress, "/v1/verify", pAuditor, nil); code == 200 {
		t.Fatal("expired authorization left actual listener active")
	}
	plan.Generation, plan.ExpiresUnix, plan.MaxRunning = 3, time.Now().Add(time.Minute).Unix(), 2
	apply(plan, false)
	third := wait(func(s worldruntime.RuntimeStatus) bool {
		return find(s, "purchase").Effective == "ready" && find(s, "booking").Effective == "ready"
	})
	if find(third, "purchase").LastObserved.Verification.Revision != 1 {
		t.Fatal("resumed domain lost its actual committed state")
	}
	stopController(cancel, done)
	offline := status()
	if offline.ControllerHeld || find(offline, "purchase").Effective != "stopped" || find(offline, "booking").Effective != "stopped" {
		t.Fatal("controller exit did not record owned listeners stopped")
	}
	cancelAgain, doneAgain := startController()
	reopened := wait(func(s worldruntime.RuntimeStatus) bool {
		return s.Registry.Epoch > offline.Registry.Epoch && find(s, "purchase").Effective == "ready" && find(s, "booking").Effective == "ready"
	})
	if find(reopened, "purchase").LastObserved.Verification.Revision != 1 {
		t.Fatal("reopened controller lost actual state")
	}
	// A deliberately advanced persisted epoch represents lost authority; the
	// still-running controller must close its actual listeners and cannot
	// publish a ready or stop claim under the new controller epoch.
	fencingStore, err := worldruntime.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	fencedEpoch, err := fencingStore.BeginEpoch(t.Context())
	if err != nil || fencedEpoch <= reopened.Registry.Epoch || fencingStore.Close() != nil {
		t.Fatal("could not inject changed persisted epoch", err)
	}
	select {
	case err := <-doneAgain:
		if !errors.Is(err, worldruntime.ErrControllerFenced) {
			t.Fatal("old controller did not fail closed", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("fenced controller did not exit")
	}
	cancelAgain()
	if code, _ := req(find(reopened, "purchase").LastObserved.Address, "/v1/verify", pAuditor, nil); code == 200 {
		t.Fatal("fenced controller left an actual listener running")
	}
	fenced := status()
	if fenced.ControllerHeld || find(fenced, "purchase").Effective != "unobserved" || fenced.Registry.Epoch != fencedEpoch {
		t.Fatal("stale persisted observation was presented as a current ready instance")
	}
	// Holding only the global startup lock is not evidence of a current
	// owner for the persisted epoch. The independently locked epoch marker
	// is acquired only after a new durable epoch is assigned.
	global, err := storage.OpenPrivate(filepath.Join(root, worldruntime.LockName))
	if err != nil || lockSiteFile(global, true) != nil {
		t.Fatal("global startup-window fixture failed", err)
	}
	startupWindow := status()
	unlockSiteFile(global)
	_ = global.Close()
	if startupWindow.ControllerHeld || find(startupWindow, "purchase").Effective != "unobserved" {
		t.Fatal("global startup lock was incorrectly treated as the old epoch owner")
	}
	finalCancel, finalDone := startController()
	wait(func(s worldruntime.RuntimeStatus) bool {
		return s.Registry.Epoch > fencedEpoch && find(s, "purchase").Effective == "ready" && find(s, "purchase").LastObserved.Verification.Revision == 1
	})
	stopController(finalCancel, finalDone)

	// Independently restore an earlier real backup of precisely this world.
	// Never overwrite the current state; the test alone moves its own private
	// fixture between distinct names to reproduce unapproved rollback/fork.
	base := filepath.Dir(pDir)
	restored := filepath.Join(base, "old-restored")
	if _, err := world.RestorePurchaseWorld(t.Context(), restored, oldArtifact, backup.ArtifactSHA256, pAdmin); err != nil {
		t.Fatal(err)
	}
	latest := filepath.Join(base, "state-latest")
	if err := os.Rename(pDir, latest); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(restored, pDir); err != nil {
		t.Fatal(err)
	}
	rollbackCancel, rollbackDone := startController()
	rollback := wait(func(s worldruntime.RuntimeStatus) bool {
		entry := find(s, "purchase")
		return entry.Effective == "failed" && entry.LastObserved.Reason == "world-proof-rollback" && find(s, "booking").Effective == "ready"
	})
	if find(rollback, "purchase").LastObserved.Address != "" {
		t.Fatal("rolled back world published a listener")
	}
	stopController(rollbackCancel, rollbackDone)
	branch, err := world.OpenLedger(t.Context(), pDir)
	if err != nil {
		t.Fatal(err)
	}
	pBuyer := world.LedgerCredential{Actor: "actor-buyer", Token: pTokens["actor-buyer"]}
	if _, err := branch.Apply(t.Context(), pBuyer, world.LedgerCommand{ID: "cmd-divergent-draft", Action: world.LedgerDraft, ExpectedWorldRevision: 0, OrderID: "order-divergent", ItemID: "item-paper", Units: 1, Deadline: 1800003600}); err != nil {
		t.Fatal(err)
	}
	if _, err := branch.Apply(t.Context(), pBuyer, world.LedgerCommand{ID: "cmd-divergent-submit", Action: world.LedgerSubmit, ExpectedWorldRevision: 1, OrderID: "order-divergent", ExpectedOrderRevision: 1}); err != nil {
		t.Fatal(err)
	}
	if err := branch.Close(); err != nil {
		t.Fatal(err)
	}
	forkCancel, forkDone := startController()
	wait(func(s worldruntime.RuntimeStatus) bool {
		entry := find(s, "purchase")
		return entry.Effective == "failed" && entry.LastObserved.Reason == "world-proof-rollback" && find(s, "booking").Effective == "ready"
	})
	stopController(forkCancel, forkDone)
	if err := os.Rename(pDir, filepath.Join(base, "state-divergent")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(latest, pDir); err != nil {
		t.Fatal(err)
	}
	correctCancel, correctDone := startController()
	correct := wait(func(s worldruntime.RuntimeStatus) bool {
		entry := find(s, "purchase")
		return entry.Effective == "ready" && entry.LastObserved.Verification.Revision == 1
	})
	command = world.LedgerCommand{ID: "cmd-runtime-submit", Action: world.LedgerSubmit, ExpectedWorldRevision: 1, OrderID: "order-runtime", ExpectedOrderRevision: 1}
	if code, _ := req(find(correct, "purchase").LastObserved.Address, "/v1/apply", pBuyer, command); code != 200 {
		t.Fatal("actual command before orderly stop failed", code)
	}
	stopController(correctCancel, correctDone)
	finalStatus := status()
	var finalWatermark *world.LedgerVerification
	for _, watermark := range finalStatus.Registry.Watermarks {
		if watermark.InstanceID == "purchase" {
			finalWatermark = &watermark.Verification
		}
	}
	finalObservation := find(finalStatus, "purchase").LastObserved
	if finalWatermark == nil || finalWatermark.Revision != 2 || finalObservation == nil || finalObservation.Phase != "stopped" || finalObservation.Verification == nil || *finalObservation.Verification != *finalWatermark {
		t.Fatal("immediate orderly stop did not persist final verified authority", finalStatus)
	}
	historyRaw, err := call("history", "--root", root, "--after", "0", "--limit", "256")
	var history []worldruntime.Observation
	if err != nil || json.Unmarshal(historyRaw, &history) != nil || len(history) < 15 {
		t.Fatal("durable runtime lifecycle history missing", err)
	}
	for i, observation := range history {
		if observation.Sequence != int64(i+1) {
			t.Fatal("runtime history contains a sequence gap")
		}
	}
}
