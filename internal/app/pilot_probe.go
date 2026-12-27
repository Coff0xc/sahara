package app

// Private diagnostic subset. Existing site status JSON intentionally omits it.
type pilotQueueStats struct {
	Recovery *struct {
		Since   *float64 `json:"tracked_since"`
		Refused *int64   `json:"capacity_refusals"`
	} `json:"recovery"`
}
