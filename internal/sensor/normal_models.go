package sensor

import (
	"net/http"

	"github.com/Coff0xc/sahara/internal/api"
)

// These local-operator fixtures represent a versioned, synthetic enterprise
// file catalog and cloud inventory. The objects contain only fixed test data.
const normalModelsPath = "/_sensor/models"
const fileGuide = "Facilities demonstration guide\nReview the scheduled maintenance window in the synthetic inventory.\n"

type normalRepresentation struct {
	media string
	body  string
}

var normalModels = map[string]normalRepresentation{
	normalModelsPath:                              {"application/json; charset=utf-8", `{"version":1,"scope":"synthetic-local","models":[{"id":"files","catalog":"/_sensor/models/files/catalog.json"},{"id":"cloud","catalog":"/_sensor/models/cloud/inventory.json"}]}`},
	normalModelsPath + "/files/catalog.json":      {"application/json; charset=utf-8", `{"version":1,"files":[{"id":"guide-01","name":"service-guide.txt","revision":1,"media_type":"text/plain","content":"/_sensor/models/files/service-guide.txt"}]}`},
	normalModelsPath + "/files/service-guide.txt": {"text/plain; charset=utf-8", fileGuide},
	normalModelsPath + "/cloud/inventory.json":    {"application/json; charset=utf-8", `{"version":1,"namespace":"training","region":"synthetic","services":[{"id":"inventory-api","kind":"application","desired":2,"ready":2},{"id":"maintenance-jobs","kind":"worker","desired":1,"ready":0}]}`},
}

func serveNormalModel(w http.ResponseWriter, r *http.Request, clean, peer string) {
	w.Header().Set("Cache-Control", "no-store")
	if !loopbackPeer(peer) {
		api.Text(w, http.StatusNotFound, "Not found\n")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		api.Text(w, http.StatusMethodNotAllowed, "Method not allowed\n")
		return
	}
	model, ok := normalModels[clean]
	if !ok {
		api.Text(w, http.StatusNotFound, "Not found\n")
		return
	}
	// Conditional and partial reads share the existing bounded asset behavior.
	// These routes do not access node business state or store client material.
	_ = prepareStaticRepresentation(r, model.body, model.media, "private, max-age=300").send(w)
}
