package sensor

import (
	_ "embed"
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
	//go:embed industry_page.LICENSE
	industryLicense string

	industryStyle    = industryTablerCSS + "\n" + industryCSS + "\n" + atomicview.CSS
	industryScript   = "\"use strict\";\n" + atomicview.JS + "\n" + industryJS + "\n" + industryEnvironmentJS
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
	return strings.NewReplacer(
		"{{resource}}", html.EscapeString(resource),
		"{{canonical}}", html.EscapeString(bizsim.Canonical(resource)),
		"<!--MODULE-->", atomicview.Template(resource),
	).Replace(industryDocument)
}

func industryPageCSP() string { return industryPolicy }
