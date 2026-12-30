package study

import (
	"context"
	"errors"
	"slices"

	"github.com/Coff0xc/sahara/internal/world"
)

const (
	PurchaseResourceID    = "local-purchase-ledger-v1"
	MaintenanceResourceID = "local-facility-maintenance-v1"
	BookingResourceID     = "local-hospitality-booking-v1"
	TrainingResourceID    = "local-vocational-training-v1"
	PrintResourceID       = "local-print-production-v1"
	ShipmentResourceID    = world.ShipmentResourceID
)

// LocalResourceManifest describes a shipped business application and binds
// its registered normal client task plan. Admission into this inventory does
// not confer the independent V3 high-interaction qualification.
type LocalResourceManifest struct {
	ID                 string             `json:"id"`
	DomainVersion      int                `json:"domain_version"`
	Domain             string             `json:"domain"`
	Application        []string           `json:"application"`
	LocalOperations    []string           `json:"local_operations"`
	SnapshotOperations []string           `json:"snapshot_operations"`
	RuntimeOperations  []string           `json:"runtime_operations"`
	HTTPRoutes         []string           `json:"http_routes"`
	Roles              []world.LedgerRole `json:"roles"`
	BusinessGoals      []string           `json:"business_goals"`
	Lifecycle          []string           `json:"lifecycle_in_plan"`
	StateAuthority     string             `json:"state_authority"`
	Network            string             `json:"network"`
	PlanSHA256         string             `json:"plan_sha256"`
	Verifier           string             `json:"verifier"`
	Qualification      string             `json:"qualification"`
}

type LocalResourceCatalog struct {
	Version   int                     `json:"version"`
	Scope     string                  `json:"scope"`
	Resources []LocalResourceManifest `json:"resources"`
	SHA256    string                  `json:"sha256"`
}

func localResourceBase() LocalResourceManifest {
	return LocalResourceManifest{
		LocalOperations:    []string{"init", "serve", "snapshot", "preview", "apply", "history", "verify"},
		SnapshotOperations: []string{"world resource backup", "world resource restore"},
		RuntimeOperations:  []string{"world resource runtime init", "world resource runtime preview", "world resource runtime apply", "world resource runtime run", "world resource runtime status", "world resource runtime history"},
		HTTPRoutes:         []string{"GET /v1/snapshot", "POST /v1/preview", "POST /v1/apply", "GET /v1/history", "GET /v1/verify"},
		Lifecycle:          []string{"fresh-private-initialize", "start", "normal-client-interaction", "live-backup", "stop", "hash-pinned-restore-new-private-world", "continue-and-verify-restored-world", "verify-original-world-preserved", "remove-private-synthetic-study-state"},
		StateAuthority:     "private-local-sqlite", Network: "literal-loopback", Qualification: "local-application-candidate-pending-v3-qualification",
	}
}

func LocalBusinessResources() LocalResourceCatalog {
	purchase, maintenance, booking, training, printing := localResourceBase(), localResourceBase(), localResourceBase(), localResourceBase(), localResourceBase()
	purchaseSpec, _ := purchaseGenesis()
	purchasePlan := purchaseLivePlan()
	purchase.ID, purchase.DomainVersion, purchase.Domain = PurchaseResourceID, world.LedgerVersion, "purchase-orders-and-inventory"
	purchase.Application = []string{"world", "ledger"}
	purchase.LocalOperations = append(purchase.LocalOperations, "advise")
	for _, actor := range purchaseSpec.Actors {
		if !slices.Contains(purchase.Roles, actor.Role) {
			purchase.Roles = append(purchase.Roles, actor.Role)
		}
	}
	for _, flow := range purchasePlan {
		purchase.BusinessGoals = append(purchase.BusinessGoals, flow.Goal)
	}
	purchase.PlanSHA256, purchase.Verifier = purchaseLivePlanDigest(purchaseSpec, purchasePlan), "purchase-live"
	maintenancePlan := buildMaintenanceLivePlan()
	maintenance.ID, maintenance.DomainVersion, maintenance.Domain = MaintenanceResourceID, world.MaintenanceVersion, "facility-maintenance-and-technician-capacity"
	maintenance.Application = []string{"world", "maintenance"}
	maintenance.LocalOperations = append(maintenance.LocalOperations, "advise")
	for _, actor := range maintenancePlan.Genesis.Actors {
		if !slices.Contains(maintenance.Roles, actor.Role) {
			maintenance.Roles = append(maintenance.Roles, actor.Role)
		}
	}
	maintenance.BusinessGoals = slices.Clone(maintenancePlan.Goals)
	maintenance.PlanSHA256, maintenance.Verifier = maintenanceLivePlanDigest(maintenancePlan), "maintenance-live"
	bookingPlan := buildBookingLivePlan()
	booking.ID, booking.DomainVersion, booking.Domain = BookingResourceID, world.BookingVersion, "hospitality-room-reservations-stays-and-credit"
	booking.Application = []string{"world", "booking"}
	booking.LocalOperations = append(booking.LocalOperations, "advise")
	for _, actor := range bookingPlan.Genesis.Actors {
		if !slices.Contains(booking.Roles, actor.Role) {
			booking.Roles = append(booking.Roles, actor.Role)
		}
	}
	booking.BusinessGoals = slices.Clone(bookingPlan.Goals)
	booking.PlanSHA256, booking.Verifier = bookingLivePlanDigest(bookingPlan), "booking-live"
	trainingPlan := buildTrainingLivePlan()
	training.ID, training.DomainVersion, training.Domain = TrainingResourceID, world.TrainingVersion, "vocational-training-seat-admission-progress-and-assessment"
	training.Application = []string{"world", "training"}
	for _, actor := range trainingPlan.Genesis.Actors {
		if !slices.Contains(training.Roles, actor.Role) {
			training.Roles = append(training.Roles, actor.Role)
		}
	}
	training.BusinessGoals = slices.Clone(trainingPlan.Goals)
	training.PlanSHA256, training.Verifier = trainingLivePlanDigest(trainingPlan), "training-live"
	printPlan := buildPrintLivePlan()
	printing.ID, printing.DomainVersion, printing.Domain = PrintResourceID, world.PrintVersion, "print-products-material-reservations-production-and-quality"
	printing.Application = []string{"world", "print"}
	for _, actor := range printPlan.Genesis.Actors {
		if !slices.Contains(printing.Roles, actor.Role) {
			printing.Roles = append(printing.Roles, actor.Role)
		}
	}
	printing.BusinessGoals = slices.Clone(printPlan.Goals)
	printing.PlanSHA256, printing.Verifier = printLivePlanDigest(printPlan), "print-live"
	shipment := localResourceBase()
	shipmentPlan := buildShipmentLivePlan()
	shipment.ID, shipment.DomainVersion, shipment.Domain = ShipmentResourceID, world.ShipmentVersion, "warehouse-stock-transfers-and-shipment-receipts"
	shipment.Application = []string{"world", "shipment"}
	shipment.LocalOperations = append(shipment.LocalOperations, "example", "replay")
	shipment.HTTPRoutes = append(shipment.HTTPRoutes, "GET /v1/replay")
	for _, actor := range shipmentPlan.Genesis.Actors {
		shipment.Roles = append(shipment.Roles, actor.Role)
	}
	shipment.BusinessGoals = slices.Clone(shipmentPlan.Goals)
	shipment.PlanSHA256, shipment.Verifier = shipmentLivePlanDigest(shipmentPlan), "shipment-live"
	catalog := LocalResourceCatalog{Version: 1, Scope: "synthetic-local", Resources: []LocalResourceManifest{purchase, maintenance, booking, training, printing, shipment}}
	catalog.SHA256 = businessDigest(catalog)
	return catalog
}

type LocalResourceVerification struct {
	Version       int                    `json:"version"`
	CatalogSHA256 string                 `json:"catalog_sha256"`
	Resource      LocalResourceManifest  `json:"resource"`
	Passed        bool                   `json:"passed"`
	Purchase      *PurchaseLiveReport    `json:"purchase,omitempty"`
	Maintenance   *MaintenanceLiveReport `json:"maintenance,omitempty"`
	Booking       *BookingLiveReport     `json:"booking,omitempty"`
	Training      *TrainingLiveReport    `json:"training,omitempty"`
	Print         *PrintLiveReport       `json:"print,omitempty"`
	Shipment      *ShipmentLiveReport    `json:"shipment,omitempty"`
}

// VerifyLocalBusinessResource executes the selected built-in plan against a
// pinned local executable; it accepts no caller-provided endpoints or tasks.
func VerifyLocalBusinessResource(ctx context.Context, id, binary, expectedSHA string) (LocalResourceVerification, error) {
	catalog := LocalBusinessResources()
	index := slices.IndexFunc(catalog.Resources, func(resource LocalResourceManifest) bool { return resource.ID == id })
	if index < 0 {
		return LocalResourceVerification{}, errors.New("unknown local business resource")
	}
	resource := catalog.Resources[index]
	result := LocalResourceVerification{Version: 1, CatalogSHA256: catalog.SHA256, Resource: resource}
	switch resource.ID {
	case ShipmentResourceID:
		report, err := RunShipmentLive(ctx, binary, expectedSHA)
		result.Shipment = &report
		if resource.PlanSHA256 != report.PlanSHA256 {
			return result, errors.New("shipment plan no longer matches resource manifest")
		}
		result.Passed = err == nil && report.Passed
		return result, err
	case PurchaseResourceID:
		report, err := RunPurchaseLive(ctx, binary, expectedSHA)
		result.Purchase = &report
		if resource.PlanSHA256 != report.PlanSHA256 {
			return result, errors.New("purchase plan no longer matches resource manifest")
		}
		result.Passed = err == nil && report.Passed
		return result, err
	case MaintenanceResourceID:
		report, err := RunMaintenanceLive(ctx, binary, expectedSHA)
		result.Maintenance = &report
		if resource.PlanSHA256 != report.PlanSHA256 {
			return result, errors.New("maintenance plan no longer matches resource manifest")
		}
		result.Passed = err == nil && report.Passed
		return result, err
	case BookingResourceID:
		report, err := RunBookingLive(ctx, binary, expectedSHA)
		result.Booking = &report
		if resource.PlanSHA256 != report.PlanSHA256 {
			return result, errors.New("booking plan no longer matches resource manifest")
		}
		result.Passed = err == nil && report.Passed
		return result, err
	case TrainingResourceID:
		report, err := RunTrainingLive(ctx, binary, expectedSHA)
		result.Training = &report
		if resource.PlanSHA256 != report.PlanSHA256 {
			return result, errors.New("training plan no longer matches resource manifest")
		}
		result.Passed = err == nil && report.Passed
		return result, err
	case PrintResourceID:
		report, err := RunPrintLive(ctx, binary, expectedSHA)
		result.Print = &report
		if resource.PlanSHA256 != report.PlanSHA256 {
			return result, errors.New("print plan no longer matches resource manifest")
		}
		result.Passed = err == nil && report.Passed
		return result, err
	default:
		return result, errors.New("local resource has no executable verifier")
	}
}
