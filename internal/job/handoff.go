package job

import (
	"crypto/sha256"
	"encoding/hex"
)

const (
	Receipt    = "job_review_receipt"
	SSHOffered = "handoff_ssh_offered"
	SSHJoined  = "handoff_ssh_joined"
	MCPOffered = "handoff_mcp_offered"
	MCPJoined  = "handoff_mcp_joined"
	FullReview = "handoff_review_complete"
)

func HandoffProof(ref string) (string, bool) {
	if !refPattern.MatchString(ref) {
		return "", false
	}
	sum := sha256.Sum256([]byte("job-handoff-v1:" + ref))
	return hex.EncodeToString(sum[:]), true
}
