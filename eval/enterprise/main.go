// Offline verification for delivery scopes and synthetic business records.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
)

func run(in io.Reader, out io.Writer, now time.Time) int {
	var scope enterprise.Scope
	if enterprise.Decode(in, &scope) != nil {
		return 2
	}
	reports, err := scope.Check(now)
	if err != nil {
		return 2
	}
	status := 0
	for _, r := range reports {
		if len(r.Blockers) > 0 {
			status = 1
		}
	}
	if json.NewEncoder(out).Encode(map[string]any{
		"format": "sahara-scope-check-v1", "source": scope.Source, "revision": scope.Revision,
		"field_authorized": false, "sites": reports,
	}) != nil {
		return 2
	}
	return status
}

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "admission":
			os.Exit(runAdmission(os.Args[2:], os.Stdin, os.Stdout))
		case "regression":
			os.Exit(runRegression(os.Args[2:], os.Stdin, os.Stdout))
		case "delivery":
			os.Exit(runDelivery(os.Args[2:], os.Stdin, os.Stdout))
		case "receiver-stages":
			os.Exit(runReceiverStages(os.Args[2:], os.Stdin, os.Stdout, time.Now().UTC()))
		case "fairness":
			os.Exit(runFairness(os.Args[2:], os.Stdin, os.Stdout, time.Now().UTC()))
		case "draft":
			os.Exit(runDraft(os.Args[2:], os.Stdin, os.Stdout, time.Now().UTC()))
		case "remediation":
			os.Exit(runRemediation(os.Args[2:], os.Stdin, os.Stdout, time.Now().UTC()))
		case "calendar":
			os.Exit(runCalendar(os.Args[2:], os.Stdin, os.Stdout))
		case "chain":
			os.Exit(runChain(os.Args[2:], os.Stdin, os.Stdout))
		case "summary":
			os.Exit(runSummary(os.Args[2:], os.Stdin, os.Stdout, time.Now().UTC()))
		case "events":
			os.Exit(runEvents(os.Args[2:], os.Stdin, os.Stdout))
		case "takeover-review":
			os.Exit(runTakeoverReview(os.Args[2:], os.Stdin, os.Stdout, time.Now().UTC()))
		}
	}
	checks := map[string]func(io.Reader, io.Writer, time.Time) int{
		"scope": run, "plan": runPlan, "region": runRegion, "lifecycle": runLifecycle,
		"offline": runOffline, "classification": runClassification,
		"identity": runIdentity, "capability": runCapability, "capability-study": runCapabilityStudy, "value": runValue,
		"association": runAssociation, "inquiry": runInquiry,
	}
	if len(os.Args) != 2 || checks[os.Args[1]] == nil {
		fmt.Fprintln(os.Stderr, `usage: enterprise scope|plan|region|lifecycle|offline|classification|identity|capability|capability-study|value|association|inquiry < metadata.json
  enterprise draft generate|fixture|queue BINDING PRIVATE_DIR
  enterprise draft model BINDING PRIVATE_DIR [LIMIT_1_TO_100]
  enterprise draft inspect|replay|approve|reject|revise BINDING PRIVATE_DIR BATCH_SHA256
  enterprise remediation preview|preview-fixture|preview-model|apply|manual BINDING PRIVATE_DIR SHA256
  enterprise calendar sample|preview|publish|show BINDING [PRIVATE_DIR [SHA256]]
  enterprise chain BINDING PRIVATE_DIR SHA256 < review.json
  enterprise summary TRUST WINDOW < reports.json
  enterprise events tenant/region/site/residency lineage < events.ndjson
  enterprise admission shipment-review|training-review PLAN_SHA256 SITE_PUBLIC_HEX REVIEW_PUBLIC_HEX < frozen.json
  enterprise regression freeze
  enterprise regression verify PLAN_SHA256 SITE_PUBLIC_HEX REVIEW_PUBLIC_HEX
  enterprise delivery export|unsigned|demo SLOT
  enterprise delivery verify|page SLOT SITE_PUBLIC_HEX RECEIVER_PUBLIC_HEX < material.json
  enterprise receiver-stages sample|sample-issues|check PRIVATE_DIR < request.json
  enterprise takeover-review cut-digest < frozen-cut.json
  enterprise takeover-review verify REVIEW_ID CUT_SHA256 FROZEN_AT SOURCE_PUBLIC_HEX CANDIDATE_PUBLIC_HEX SOURCE_DOMAIN_SHA256 CANDIDATE_DOMAIN_SHA256 < review.json
  enterprise fairness PRIVATE_DIR < request.json`)
		os.Exit(2)
	}
	code := checks[os.Args[1]](os.Stdin, os.Stdout, time.Now().UTC())
	if code == 2 {
		fmt.Fprintln(os.Stderr, "invalid enterprise input or output")
	}
	os.Exit(code)
}
