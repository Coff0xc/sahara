package model

// QueueUsage is an optional snapshot from a registered collector. Counters
// reset with its process. A zero oldest timestamp means the lane is empty.
type QueueUsage struct {
	Capacity      int       `json:"capacity_per_lane"`
	Ordinary      QueueLane `json:"ordinary"`
	Lifecycle     QueueLane `json:"lifecycle"`
	Refused       uint64    `json:"refused"`
	ReplayFailure uint64    `json:"replay_failures"`
}

type QueueLane struct {
	Depth  int   `json:"depth"`
	Oldest int64 `json:"oldest_unix"`
}
