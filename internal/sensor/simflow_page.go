package sensor

import (
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"strings"
)

// Both published endpoints serve the same document. Relative requests stay
// on the current endpoint without interpolating request data into the page.
var (
	//go:embed simflow_page.html
	fulfillmentHTML string
	//go:embed simflow_page.css
	fulfillmentCSS string
	//go:embed simflow_page.js
	fulfillmentJS string

	fulfillmentDocument = strings.NewReplacer("/*CSS*/", fulfillmentCSS, "/*JS*/", fulfillmentJS).Replace(fulfillmentHTML)
	fulfillmentPolicy   = "default-src 'none'; connect-src 'self'; form-action 'none'; frame-ancestors 'none'; base-uri 'none'; " +
		"style-src " + fulfillmentHash(fulfillmentCSS) + "; script-src " + fulfillmentHash(fulfillmentJS)
)

func fulfillmentHash(source string) string {
	// Browsers normalize CRLF to LF during HTML parsing.
	sum := sha256.Sum256([]byte(strings.ReplaceAll(source, "\r\n", "\n")))
	return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
}

func fulfillmentPage(_ string) string { return fulfillmentDocument }
func fulfillmentPageCSP() string      { return fulfillmentPolicy }
