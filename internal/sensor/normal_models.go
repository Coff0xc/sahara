package sensor

import (
	"net/http"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/model"
)

// These local-operator fixtures represent versioned, synthetic enterprise catalogs. The objects contain only fixed test data.
const normalModelsPath = "/_sensor/models"
const fileGuide = "Facilities demonstration guide\nReview the scheduled maintenance window in the synthetic inventory.\n"

type normalRepresentation struct {
	usage int
	media string
	body  string
}

var normalModels = map[string]normalRepresentation{
	normalModelsPath:                                                              {model.LocalCloud, "application/json; charset=utf-8", `{"version":1,"scope":"synthetic-local","models":[{"id":"files","catalog":"/_sensor/models/files/catalog.json"},{"id":"cloud","catalog":"/_sensor/models/cloud/inventory.json"},{"id":"docker","catalog":"/_sensor/models/docker/v1.45/containers/json"},{"id":"kubernetes","catalog":"/_sensor/models/kubernetes/apis/apps/v1/namespaces/training/deployments"},{"id":"shares","catalog":"/_sensor/models/shares/catalog.json"},{"id":"desktops","catalog":"/_sensor/models/desktops/catalog.json"}]}`},
	normalModelsPath + "/files/catalog.json":                                      {model.LocalFiles, "application/json; charset=utf-8", `{"version":1,"files":[{"id":"guide-01","name":"service-guide.txt","revision":1,"media_type":"text/plain","content":"/_sensor/models/files/service-guide.txt"}]}`},
	normalModelsPath + "/files/service-guide.txt":                                 {model.LocalFiles, "text/plain; charset=utf-8", fileGuide},
	normalModelsPath + "/cloud/inventory.json":                                    {model.LocalCloud, "application/json; charset=utf-8", `{"version":1,"namespace":"training","region":"synthetic","services":[{"id":"inventory-api","kind":"application","desired":2,"ready":2},{"id":"maintenance-jobs","kind":"worker","desired":1,"ready":0}]}`},
	normalModelsPath + "/docker/v1.45/containers/json":                            {model.LocalDocker, "application/json; charset=utf-8", `[{"Id":"71cf295a0a214e10c3a6ded179d61930039db8f8308c135b1b3296f0068f7f91","Names":["/inventory-api-1"],"Image":"synthetic/inventory:1","State":"running","Status":"Up","Labels":{"namespace":"training","service":"inventory-api"}},{"Id":"a9943d03d47439c49c7061490be24b246e2aee5a5887407fa8795ffe8051b69a","Names":["/inventory-api-2"],"Image":"synthetic/inventory:1","State":"running","Status":"Up","Labels":{"namespace":"training","service":"inventory-api"}}]`},
	normalModelsPath + "/kubernetes/apis/apps/v1/namespaces/training/deployments": {model.LocalKubernetes, "application/json; charset=utf-8", `{"apiVersion":"apps/v1","kind":"DeploymentList","metadata":{"resourceVersion":"1"},"items":[{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"inventory-api","namespace":"training","generation":1},"spec":{"replicas":2},"status":{"replicas":2,"readyReplicas":2}},{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"maintenance-jobs","namespace":"training","generation":1},"spec":{"replicas":1},"status":{"replicas":0,"readyReplicas":0}}]}`},
	normalModelsPath + "/shares/catalog.json":                                     {model.LocalShares, "application/json; charset=utf-8", `{"version":1,"shares":[{"id":"guides","access":"read_only","files":"/_sensor/models/files/catalog.json"}]}`},
	normalModelsPath + "/desktops/catalog.json":                                   {model.LocalDesktops, "application/json; charset=utf-8", `{"version":1,"desktops":[{"id":"training-01","status":"available","access":"view_only","details":"/_sensor/models/desktops/training-01.json"}]}`},
	normalModelsPath + "/desktops/training-01.json":                               {model.LocalDesktops, "application/json; charset=utf-8", `{"version":1,"id":"training-01","display":{"width":1366,"height":768},"applications":["inventory-api"],"guide":"/_sensor/models/files/service-guide.txt"}`},
}

func (v *Runtime) serveNormalModel(w http.ResponseWriter, r *http.Request, clean, peer string) {
	w.Header().Set("Cache-Control", "no-store")
	if !loopbackPeer(peer) {
		api.Text(w, http.StatusNotFound, "Not found\n")
		return
	}
	resource, ok := normalModels[clean]
	if !ok {
		api.Text(w, http.StatusNotFound, "Not found\n")
		return
	}
	record := func(served bool) {
		if clean != normalModelsPath {
			v.modelUsage[resource.usage].record(served)
		}
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		record(false)
		w.Header().Set("Allow", "GET, HEAD")
		api.Text(w, http.StatusMethodNotAllowed, "Method not allowed\n")
		return
	}
	reply := prepareStaticRepresentation(r, resource.body, resource.media, "private, max-age=300")
	err := reply.send(w)
	record(err == nil && reply.status < 400)
}
