package casework

import (
	"regexp"
	"slices"

	"github.com/Coff0xc/sahara/internal/job"
)

var (
	businessSHA   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	businessSite  = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	businessAsset = regexp.MustCompile(`^asset-[a-z0-9]+(?:[-_][a-z0-9]+)*$`)
)

type BusinessProof struct {
	Site             string `json:"site"`
	Asset            string `json:"asset"`
	Generation       int    `json:"deployment_generation"`
	Revision         int    `json:"business_revision"`
	State            string `json:"state"`
	InventorySHA256  string `json:"inventory_sha256"`
	SourceEvent      string `json:"source_event"`
	PreviousRevision string `json:"previous_revision_event,omitempty"`
	EffectiveMS      int64  `json:"effective_unix_ms"`
	SnapshotMS       int64  `json:"snapshot_unix_ms"`
	ReplyStatus      int    `json:"reply_status"`
}

// ProjectBusiness retains only scoped synthetic identifiers and times. The
// displayed business record, role labels and request data stay out of a case.
func ProjectBusiness(object job.Object, received int64, status int) *BusinessProof {
	view := object.Business
	if view == nil || view.InventoryAccess == nil || view.EffectiveAt == nil {
		return nil
	}
	proof := &BusinessProof{
		Site: view.InventorySite, Asset: view.InventoryAccess.AssetID, Generation: object.Generation,
		Revision: object.Revision, State: view.Status, InventorySHA256: view.InventorySHA256,
		SourceEvent: view.SourceEvent, PreviousRevision: view.PreviousRevisionEvent,
		EffectiveMS: view.EffectiveAt.UnixMilli(), SnapshotMS: view.SnapshotAt.UnixMilli(), ReplyStatus: status,
	}
	if !proof.ValidAt(received) {
		return nil
	}
	return proof
}

// ValidAt checks that the scoped business proof could have been observed at received.
func (proof BusinessProof) ValidAt(received int64) bool {
	return businessSite.MatchString(proof.Site) && len(proof.Asset) <= 40 && businessAsset.MatchString(proof.Asset) &&
		proof.ReplyStatus >= 100 && proof.ReplyStatus <= 599 && proof.Generation > 0 && proof.Revision > 0 && proof.Revision <= 1000000000 &&
		slices.Contains([]string{"approved", "reapproved", "withdrawn", "held", "expired"}, proof.State) &&
		businessSHA.MatchString(proof.InventorySHA256) && businessSHA.MatchString(proof.SourceEvent) &&
		((proof.Revision == 1 && proof.PreviousRevision == "") ||
			(proof.Revision > 1 && proof.SourceEvent != proof.PreviousRevision && businessSHA.MatchString(proof.PreviousRevision))) &&
		proof.EffectiveMS > 0 && proof.EffectiveMS <= proof.SnapshotMS && proof.SnapshotMS <= received
}
