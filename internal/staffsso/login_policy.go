package staffsso

import (
	"crypto/sha256"
	"encoding/json"
)

// LoginProfile is used only as an input to a site-keyed, grant-specific
// audit binding. A login against a different identity provider, client,
// callback or assurance policy must not count towards enabling enforcement.
func (c *Client) LoginProfile() [32]byte {
	s := c.settings
	fields, _ := json.Marshal([]any{
		s.Origin, s.Issuer, s.ClientID, s.auth, s.token, s.keys,
		s.amr, s.acr, sha256.Sum256([]byte(s.secret)), s.rootsDigest,
	})
	return sha256.Sum256(fields)
}
