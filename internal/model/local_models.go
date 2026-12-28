package model

// LocalModelHealth describes a process-local fixture. These values are not
// visitor or evidence counts and do not imply external reachability.
type LocalModelHealth struct {
	Protocol string `json:"protocol"`
	Enabled  bool   `json:"enabled"`
	Served   uint64 `json:"served"`
	Rejected uint64 `json:"rejected"`
}

// This fixed order is part of the separately negotiated v1 extension.
const (
	LocalDNS = iota
	LocalPostgres
	LocalFiles
	LocalCloud
	LocalDocker
	LocalKubernetes
	LocalShares
	LocalDesktops
	LocalModelCount
)

func LocalModelNames() [LocalModelCount]string {
	return [LocalModelCount]string{"dns", "postgresql", "file-model", "cloud-model", "docker-model", "kubernetes-model", "share-model", "desktop-model"}
}

func validLocalModels(rows []LocalModelHealth) bool {
	if rows == nil {
		return true
	}
	if len(rows) != LocalModelCount {
		return false
	}
	for i, name := range LocalModelNames() {
		r := rows[i]
		if r.Protocol != name || r.Served >= 1<<53 || r.Rejected >= 1<<53 || !r.Enabled && (r.Served != 0 || r.Rejected != 0) {
			return false
		}
	}
	return true
}
