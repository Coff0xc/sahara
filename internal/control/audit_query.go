package control

import (
	"strconv"

	"github.com/Coff0xc/sahara/internal/store"
)

// New options always use the redacted projection, never the legacy export.
func auditReviewOption(q *store.AuditReview, name, value string) bool {
	if q == nil {
		return false
	}
	switch name {
	case "view":
		return value == "review"
	case "snapshot":
		q.Snapshot = value
	case "result":
		q.Result = value
	case "call_id":
		q.CallID = value
	case "id", "scene_version", "release":
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil || n < 1 || strconv.FormatInt(n, 10) != value {
			return false
		}
		switch name {
		case "id":
			q.ID = n
		case "scene_version":
			q.SceneVersion = n
		case "release":
			q.Release = n
		}
	default:
		return false
	}
	return true
}
