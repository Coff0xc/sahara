package sensor

import (
	_ "embed"
	"encoding/json"
	"html"
	"strings"
	"sync"

	"github.com/Coff0xc/sahara/internal/atomicview"
	"github.com/Coff0xc/sahara/internal/bizsim"
)

var (
	//go:embed industry_page.html
	industryHTML string
	//go:embed industry_page_tabler.css
	industryTablerCSS string
	//go:embed industry_page.css
	industryCSS string
	//go:embed industry_page.js
	industryJS string
	//go:embed industry_page_profile.js
	industryProfileJS string
	//go:embed industry_page_board.js
	industryBoardJS string
	//go:embed industry_page_insights.js
	industryInsightsJS string
	//go:embed industry_page_requests.js
	industryRequestsJS string
	//go:embed industry_page.LICENSE
	industryLicense string

	industryStyle  = strings.Join([]string{industryTablerCSS, industryCSS, atomicview.CSS, atomicview.PageCSS}, "\n")
	industryScript = strings.Join([]string{
		"\"use strict\";", atomicview.JS, industryProfileJS, industryInsightsJS,
		industryBoardJS, industryRequestsJS, industryJS, industryEnvironmentJS, atomicview.PageJS,
	}, "\n")
	industryLayout = strings.NewReplacer(
		"/*CSS*/", industryStyle,
		"/*JS*/", industryScript,
		"<!--LICENSE-->", "<!--\n"+industryLicense+"\n-->",
	).Replace(industryHTML)
	// Only the opening tag and the module slot vary by resource. Split once
	// so the renderer never searches the entire inlined CSS/JS on a hit.
	industryTag, industryContent, _ = strings.Cut(industryLayout, "<head>")
	industryBody, industryTail, _   = strings.Cut(industryContent, "<!--MODULE-->")
	industryPolicy                  = "default-src 'none'; connect-src 'self'; form-action 'none'; frame-ancestors 'none'; base-uri 'none'; " +
		"style-src " + fulfillmentHash(industryStyle) + "; script-src " + fulfillmentHash(industryScript)
	// Cache only immutable, compiled metadata. Authorized offline components
	// are read afresh and no session, scene or ledger information is cached.
	industryProfiles sync.Map
)

func industryOpeningTag(resource string) string {
	if encoded, ok := industryProfiles.Load(resource); ok {
		return encoded.(string)
	}
	profile := "null"
	if p, ok := bizsim.Profile(resource); ok {
		data, err := json.Marshal(p)
		if err != nil {
			return ""
		}
		profile = html.EscapeString(string(data))
	}
	tag := strings.NewReplacer(
		"{{profile}}", profile,
		"{{resource}}", html.EscapeString(resource),
		"{{canonical}}", html.EscapeString(bizsim.Canonical(resource)),
	).Replace(industryTag)
	industryProfiles.Store(resource, tag)
	return tag
}

func industryPage(resource string) string {
	if !bizsim.Registered(resource) {
		return ""
	}
	tag := industryOpeningTag(resource)
	if tag == "" {
		return ""
	}
	return tag + "<head>" + industryBody + atomicview.Template(resource) + atomicview.PageTemplate(resource) + industryTail
}

func industryPageCSP() string { return industryPolicy }
