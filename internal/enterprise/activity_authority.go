package enterprise

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
)

const ActivityAuthorityFormat = "sahara-regional-activity-authority-v1"

type ActivityAuthorityIdentity struct {
	Format  string     `json:"format"`
	ID      string     `json:"authority_id"`
	Backend string     `json:"backend"`
	Scope   EventScope `json:"scope"`
}

func (i ActivityAuthorityIdentity) Valid() bool {
	return i.Format == ActivityAuthorityFormat && ActivityOperationID(i.ID) && i.Scope.Valid() && (i.Backend == "sqlite" || i.Backend == "postgres")
}

type ActivityCheckpoint struct {
	ActivityAuthorityIdentity
	Sequence int64  `json:"sequence"`
	Head     string `json:"head"`
}

func (p ActivityCheckpoint) Valid() bool {
	return p.ActivityAuthorityIdentity.Valid() && p.Sequence >= 0 && activitySHA(p.Head) && p.Head != strings.Repeat("0", 64)
}

// ActivityChange is one immutable business record. In normal operation its
// local durable intent holds the independently authorized cross-kind ID fence.
// No API body or regional observation can directly create these changes.
type ActivityChange struct {
	Grant    *ActivityAuthorization `json:"grant,omitempty"`
	Accepted *ActivityRecord        `json:"accepted,omitempty"`
	Conflict *ActivityConflict      `json:"conflict,omitempty"`
}

func (c ActivityChange) Key() string {
	switch {
	case c.Grant != nil && c.Accepted == nil && c.Conflict == nil:
		return "grant/" + c.Grant.Operation
	case c.Grant == nil && c.Accepted != nil && c.Conflict == nil:
		return "accepted/" + c.Accepted.EventID
	case c.Grant == nil && c.Accepted == nil && c.Conflict != nil:
		return "conflict/" + c.Conflict.EventID + "/" + c.Conflict.InputDigest
	}
	return ""
}

func (c ActivityChange) SHA256() (string, error) {
	raw, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:]), nil
}

// ActivityMigration binds the source's verified audit checkpoint and ordered
// logical activity history to the completed offline import.
type ActivityMigration struct {
	SourceSequence int64  `json:"source_sequence"`
	SourceHead     string `json:"source_head"`
	ChangesSHA256  string `json:"changes_sha256"`
}

type ActivityState struct {
	Grant     ActivityAuthorization `json:"grant"`
	Accepted  *ActivityRecord       `json:"accepted,omitempty"`
	Conflicts []ActivityConflict    `json:"conflicts"`
}

// ActivityChangesSHA256 binds ordered typed records rather than physical SQL
// storage bytes, so a verified source and regional target can compare them.
func ActivityChangesSHA256(changes []ActivityChange) (string, error) {
	h := sha256.New()
	e := json.NewEncoder(h)
	for _, change := range changes {
		if err := e.Encode(change); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
