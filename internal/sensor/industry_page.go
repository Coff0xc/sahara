package sensor

import (
	_ "embed"
	"encoding/json"
	"html"
	"strings"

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
	//go:embed industry_page.LICENSE
	industryLicense string

	industryStyle    = strings.Join([]string{industryTablerCSS, industryCSS, atomicview.CSS, atomicview.PageCSS}, "\n")
	industryScript   = strings.Join([]string{"\"use strict\";", atomicview.JS, industryProfileJS, industryJS, industryEnvironmentJS, atomicview.PageJS}, "\n")
	industryDocument = strings.NewReplacer(
		"/*CSS*/", industryStyle,
		"/*JS*/", industryScript,
		"<!--LICENSE-->", "<!--\n"+industryLicense+"\n-->",
	).Replace(industryHTML)
	industryPolicy = "default-src 'none'; connect-src 'self'; form-action 'none'; frame-ancestors 'none'; base-uri 'none'; " +
		"style-src " + fulfillmentHash(industryStyle) + "; script-src " + fulfillmentHash(industryScript)
)

func industryPage(resource string) string {
	if !bizsim.Registered(resource) {
		return ""
	}
	// Keep per-resource data outside executable content. The script and style
	// hashes stay constant for legacy endpoints and every registered recipe.
	profile := "null"
	if p, ok := bizsim.Profile(resource); ok {
		data, err := json.Marshal(p)
		if err != nil {
			return ""
		}
		profile = html.EscapeString(string(data))
	}
	return strings.NewReplacer(
		"{{profile}}", profile,
		"{{resource}}", html.EscapeString(resource),
		"{{canonical}}", html.EscapeString(bizsim.Canonical(resource)),
		"<!--MODULE-->", atomicview.Template(resource)+atomicview.PageTemplate(resource),
	).Replace(industryDocument)
}

func industryPageCSP() string { return industryPolicy }
