package study

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/world"
)

const localStudyRejection = "registered synthetic command rejection"

func localStudyTestCredential() world.LedgerCredential {
	return world.LedgerCredential{Actor: "actor-test", Token: base64.RawURLEncoding.EncodeToString(make([]byte, 32))}
}

// Re-executed only as a controlled local child process by the following test.
func TestLocalBusinessCommandFixture(t *testing.T) {
	switch os.Getenv("SAHARA_STUDY_LOCAL_COMMAND_FIXTURE") {
	case "expected":
		fmt.Fprintln(os.Stderr, localStudyRejection)
		os.Exit(1)
	case "unrelated":
		fmt.Fprintln(os.Stderr, "unrelated command error")
		os.Exit(1)
	case "success-invalid-json":
		fmt.Fprintln(os.Stdout, "not JSON")
		os.Exit(0)
	case "leaked-token":
		fmt.Fprintln(os.Stderr, localStudyTestCredential().Token)
		os.Exit(1)
	case "leaked-digest":
		decoded, _ := base64.RawURLEncoding.DecodeString(localStudyTestCredential().Token)
		fmt.Fprintf(os.Stderr, "%x\n", sha256.Sum256(decoded))
		os.Exit(1)
	case "timeout":
		time.Sleep(2 * time.Second)
		fmt.Fprintln(os.Stderr, localStudyRejection)
		os.Exit(1)
	}
}

func TestLocalBusinessRejectionIsAnObservedExit(t *testing.T) {
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	credential := localStudyTestCredential()
	for _, fixture := range []string{"expected", "unrelated", "success-invalid-json", "leaked-token", "leaked-digest", "timeout"} {
		t.Run(fixture, func(t *testing.T) {
			t.Setenv("SAHARA_STUDY_LOCAL_COMMAND_FIXTURE", fixture)
			ctx := t.Context()
			if fixture == "timeout" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 100*time.Millisecond)
				defer cancel()
			}
			run := &localBusinessRun{ctx: ctx, program: program, root: t.TempDir(), credentials: map[string]world.LedgerCredential{credential.Actor: credential}}
			err := run.invokeRejected(localStudyRejection, "-test.run=^TestLocalBusinessCommandFixture$")
			if (err == nil) != (fixture == "expected") {
				t.Fatalf("unexpected rejection verification result %v", err)
			}
			if run.commands != 1 {
				t.Fatal("fixture did not launch a real process")
			}
		})
	}
}

func TestLocalBusinessRejectionRequiresRegisteredHTTPError(t *testing.T) {
	for _, reason := range []string{"permission_denied", "unrelated_rejection"} {
		t.Run(reason, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": reason})
			}))
			defer server.Close()
			run := &localBusinessRun{ctx: t.Context(), client: server.Client(), server: &localBusinessServer{address: server.Listener.Addr().String()}, budget: 1}
			err := run.request("", "/v1/snapshot", nil, http.StatusForbidden, nil)
			if (err == nil) != (reason == "permission_denied") {
				t.Fatalf("HTTP rejection classified incorrectly: %v", err)
			}
		})
	}
}

func TestLocalBusinessRunRefusesUnpinnedExecutable(t *testing.T) {
	if localBusinessFixedVolume("//example.invalid/local/program") || localBusinessFixedVolume("relative-program") {
		t.Fatal("non-local or relative executable passed the local volume boundary")
	}
	// A benign regular file suffices to test the copy and hash pin without
	// launching it or depending on the host's executable format.
	source := filepath.Join(t.TempDir(), "local-program")
	contents := []byte("synthetic executable byte fixture")
	if err := os.WriteFile(source, contents, 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := privatefile.MkdirTemp(t.TempDir(), "stage-")
	if err != nil {
		t.Fatal(err)
	}
	sha := sha256.Sum256(contents)
	copyPath, err := stageLocalStudyExecutable(root, source, hex.EncodeToString(sha[:]))
	if err != nil {
		t.Fatal(err)
	}
	copyBytes, err := os.ReadFile(copyPath)
	if err != nil || string(copyBytes) != string(contents) || filepath.Dir(copyPath) != root {
		t.Fatal("staged executable differs from pinned local bytes", err)
	}
	badDigest := strings.Repeat("0", 64)
	shipment, err := RunShipmentLive(t.Context(), source, badDigest)
	if err == nil || shipment.Passed || shipment.Failure == "" || shipment.HTTPRequests != 0 || shipment.ProcessStarts != 0 || !shipment.PrivateStateRemoved || shipment.ExecutableSHA256 != "" {
		t.Fatalf("unpinned shipment run acquired execution authority: %+v", shipment)
	}
	purchase, err := RunPurchaseLive(t.Context(), source, badDigest)
	if err == nil || purchase.Passed || purchase.Failure == "" || purchase.HTTPRequests != 0 || purchase.ProcessStarts != 0 || !purchase.PrivateStateRemoved || purchase.ExecutableSHA256 != "" {
		t.Fatalf("unpinned purchase run acquired execution authority: %+v", purchase)
	}
	maintenance, err := RunMaintenanceLive(t.Context(), source, badDigest)
	if err == nil || maintenance.Passed || maintenance.Failure == "" || maintenance.HTTPRequests != 0 || maintenance.ProcessStarts != 0 || !maintenance.PrivateStateRemoved || maintenance.ExecutableSHA256 != "" {
		t.Fatalf("unpinned maintenance run acquired execution authority: %+v", maintenance)
	}
	booking, err := RunBookingLive(t.Context(), source, badDigest)
	if err == nil || booking.Passed || booking.Failure == "" || booking.HTTPRequests != 0 || booking.ProcessStarts != 0 || !booking.PrivateStateRemoved || booking.ExecutableSHA256 != "" {
		t.Fatalf("unpinned booking run acquired execution authority: %+v", booking)
	}
}

func TestLocalBusinessOraclesRejectMutatedState(t *testing.T) {
	_, purchaseExpected := purchaseGenesis()
	_, maintenanceExpected := maintenancePlanGenesis()
	_, bookingExpected := bookingPlanGenesis()
	credential := world.LedgerCredential{Actor: "actor-auditor", Token: strings.Repeat("a", 43)}
	// This fixture tests the independent checker, not the production business
	// service. Returning HTTP success and valid JSON must not be sufficient.
	for _, test := range []struct {
		name     string
		response any
		execute  func(*localBusinessRun) error
	}{
		{"purchase-stock-changed", func() world.LedgerState {
			mutated := purchaseExpected
			mutated.Items = append([]world.LedgerStock(nil), mutated.Items...)
			mutated.Items[0].OnHandUnits++
			return mutated
		}(), func(run *localBusinessRun) error {
			live := purchaseLive{localBusinessRun: run, state: purchaseExpected}
			return live.snapshot("independent-mutated-stock")
		}},
		{"maintenance-availability-changed", func() world.MaintenanceState {
			mutated := cloneMaintenancePlanState(maintenanceExpected)
			mutated.Assets[0].Serviceable = false
			return mutated
		}(), func(run *localBusinessRun) error {
			live := maintenanceLive{localBusinessRun: run, state: maintenanceExpected}
			return live.snapshot()
		}},
		{"booking-credit-changed", func() world.BookingState {
			mutated := cloneBookingPlanState(bookingExpected)
			bookingPlanActor(&mutated, "actor-guest").HeldCents = 1
			return mutated
		}(), func(run *localBusinessRun) error {
			live := bookingLive{localBusinessRun: run, state: bookingExpected}
			return live.snapshot()
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/snapshot" || r.Header.Get("X-World-Actor") != credential.Actor || r.Header.Get("Authorization") != "Bearer "+credential.Token {
					t.Error("independent checker did not query the authorized snapshot")
				}
				_ = json.NewEncoder(w).Encode(test.response)
			}))
			defer server.Close()
			run := &localBusinessRun{ctx: t.Context(), client: server.Client(), server: &localBusinessServer{address: server.Listener.Addr().String()},
				credentials: map[string]world.LedgerCredential{credential.Actor: credential}, budget: 1}
			if err := test.execute(run); err == nil || run.requests != 1 {
				t.Fatal("successful response with changed business state was not rejected")
			}
		})
	}
}
