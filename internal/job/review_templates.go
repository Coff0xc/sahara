package job

// TemplateSteps returns a fresh, editable set of read dependencies. These
// describe visible checks only. They never execute the named business action.
func TemplateSteps(name string) []ReviewStep {
	var source, ledger, evidence, check, receipt string
	switch name {
	case "purchase-review":
		return PurchaseSteps()
	case "stock-transfer":
		source, ledger, evidence, check, receipt = "transfer", "dispatch", "receiving", "transit-balance", "transfer-review"
	case "returns-review":
		source, ledger, evidence, check, receipt = "return-batch", "received", "restock", "stock-balance", "intake-review"
	case "invoice-match":
		source, ledger, evidence, check, receipt = "invoice", "unit-price", "receiving", "line-total", "billing-review"
	case "quality-release":
		source, ledger, evidence, check, receipt = "lot", "sample", "rework", "sample-total", "quality-review"
	case "model-evaluation":
		source, ledger, evidence, check, receipt = "evaluation", "test-suite", "outcomes", "case-total", "result-review"
	case "inference-capacity":
		source, ledger, evidence, check, receipt = "pool", "quota", "replicas", "headroom", "capacity-review"
	default:
		return nil
	}
	return []ReviewStep{
		{ID: source, Role: "web", Operation: "open"},
		{ID: ledger, Role: "web", Operation: "list", After: []string{source}},
		{ID: evidence, Role: "terminal", Operation: "list", After: []string{source}},
		{ID: "discrepancy", Role: "web", Operation: "list", After: []string{ledger, evidence}, When: []string{"withdrawn", "held"}},
		{ID: check, Role: "terminal", Operation: "preview", After: []string{ledger, evidence}, When: []string{"approved", "reapproved"}},
		{ID: receipt, Role: "review", Operation: "receipt", After: []string{check}},
	}
}

// ReviewMeasure is generated from a synthetic edition. It contains no
// imported record, model output, external identifier or mutable service state.
type ReviewMeasure struct {
	Metric string `json:"metric"`
	Value  int    `json:"value"`
}

func (input EnterpriseInput) reviewMeasures(event BusinessEvent) []ReviewMeasure {
	// For a common seed and edition, only unreceived units can return to
	// the origin. The reviewed invoice uses the destination's received count.
	if event.Kind == "expired" {
		return nil
	}
	n := int(input.Seed%997) + event.Edition*13
	units := 48 + n%64
	variance := 0
	if event.Kind == "withdrawn" || event.Kind == "held" {
		variance = 1 + n%7
	}
	remainder := 1 + n%8
	received, returned := units-remainder, 0
	if event.Kind == "reapproved" {
		returned = remainder
	}
	switch input.Template {
	case "stock-transfer":
		return []ReviewMeasure{{"units", units}, {"received_units", received}, {"in_transit", units - received - returned}, {"returned_units", returned}}
	case "returns-review":
		opening := 100 + n%71
		return []ReviewMeasure{{"received_units", received}, {"returned_units", returned}, {"opening_units", opening}, {"on_hand", opening + returned}}
	case "invoice-match":
		price := 1250 + n%40*25
		invoice := 0
		if event.Kind == "reapproved" {
			invoice = received * price
		}
		return []ReviewMeasure{{"received_units", received}, {"unit_cents", price}, {"expected_cents", received * price}, {"invoice_cents", invoice}}
	case "quality-release":
		rework := 1 + n%5 + variance
		return []ReviewMeasure{{"sample_units", units}, {"passed_units", units - rework}, {"rework_units", rework}}
	case "model-evaluation":
		cases, failed := units*10, n%17+variance*10
		return []ReviewMeasure{{"test_cases", cases}, {"passed_cases", cases - failed}, {"failed_cases", failed}}
	case "inference-capacity":
		replicas, idle := 8+n%16, 7-variance
		return []ReviewMeasure{{"replicas", replicas}, {"busy_replicas", replicas - idle}, {"idle_replicas", idle}}
	default:
		return nil
	}
}
