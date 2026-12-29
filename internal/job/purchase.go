package job

import (
	"fmt"
	"slices"
)

// PurchaseFlow describes synthetic units and prices. Older releases without
// this field retain their original record encoding and digest.
type PurchaseFlow struct {
	Units     int `json:"units"`
	UnitCNY   int `json:"unit_cny"`
	Budget    int `json:"budget_cny"`
	Warehouse int `json:"warehouse"`
}

func DefaultPurchase() *PurchaseFlow {
	return &PurchaseFlow{Units: 48, UnitCNY: 65, Budget: 5000, Warehouse: 3}
}

func (p PurchaseFlow) Validate(template string) error {
	switch {
	case template != "purchase-review":
		return invalid("enterprise.input.purchase", "purchase-review required")
	case p.Units < 1 || p.Units > 10000 || p.UnitCNY < 1 || p.UnitCNY > 10000:
		return invalid("enterprise.input.purchase.units", "quantity and unit price must be 1–10000")
	case p.Budget < p.Units*p.UnitCNY || p.Budget > 100000000:
		return invalid("enterprise.input.purchase.budget_cny", "budget must cover all lines and stay within 100 million")
	case p.Warehouse < 1 || p.Warehouse > 999:
		return invalid("enterprise.input.purchase.warehouse", "expected a synthetic warehouse number 1–999")
	}
	return nil
}

type PurchaseOrder struct {
	Number    string `json:"number"`
	Revision  int    `json:"revision"`
	Units     int    `json:"units"`
	Warehouse string `json:"warehouse"`
	Amount    int    `json:"amount_cny"`
	Budget    int    `json:"budget_cny"`
	Reserved  int    `json:"reserved_cny"`
	Approval  string `json:"approval"`
	Allocated int    `json:"allocated_units"`
	Review    string `json:"review"`
}

// A warehouse reservation is never a shipment. The synthetic order exposes
// the expected review outcome, never a handoff token or evidence of receipt.
func (p PurchaseFlow) Order(edition, revision int, status string) *PurchaseOrder {
	order := &PurchaseOrder{Number: fmt.Sprintf("PO-%06d", edition), Revision: revision,
		Units: p.Units, Warehouse: fmt.Sprintf("WH-%d", p.Warehouse), Amount: p.UnitCNY * p.Units,
		Budget: p.Budget, Approval: status, Review: "on_hold"}
	switch status {
	case "approved", "reapproved":
		order.Reserved, order.Allocated, order.Review = order.Amount, order.Units, "ready"
	case "withdrawn":
		order.Review = "withdrawn"
	case "expired":
		order.Review = "closed"
	}
	return order
}

// ReviewSteps are ordered dependencies for read-only views. The declared
// roles reference existing adapters. A declaration can only narrow visibility.
type ReviewStep struct {
	ID        string   `json:"id"`
	Role      string   `json:"role"`
	Operation string   `json:"operation"`
	After     []string `json:"after,omitempty"`
	From      int      `json:"from_revision,omitempty"`
	Through   int      `json:"through_revision,omitempty"`
	When      []string `json:"when,omitempty"`
	Except    []int    `json:"except_revisions,omitempty"`
	Outcomes  []string `json:"allowed_outcomes,omitempty"`
}

func PurchaseSteps() []ReviewStep {
	return []ReviewStep{
		{ID: "erp", Role: "web", Operation: "open"},
		{ID: "finance", Role: "web", Operation: "list", After: []string{"erp"}},
		{ID: "oa", Role: "web", Operation: "preview", After: []string{"finance"}, When: []string{"approved", "reapproved"}},
		{ID: "wms", Role: "terminal", Operation: "preview", After: []string{"oa"}},
		{ID: "supply-receipts", Role: "review", Operation: "receipt", After: []string{"wms"}},
	}
}

func (input EnterpriseInput) clone() EnterpriseInput {
	input.BusinessDays = slices.Clone(input.BusinessDays)
	input.ClosedDates = slices.Clone(input.ClosedDates)
	if input.Purchase != nil {
		order := *input.Purchase
		input.Purchase = &order
	}
	input.Steps = slices.Clone(input.Steps)
	for i := range input.Steps {
		step := &input.Steps[i]
		step.After = slices.Clone(step.After)
		step.When = slices.Clone(step.When)
		step.Except = slices.Clone(step.Except)
		step.Outcomes = slices.Clone(step.Outcomes)
	}
	return input
}

func (input EnterpriseInput) validateSteps(roles []View) error {
	if len(input.Steps) > 24 || input.Template == DeviceHandoff && len(input.Steps) > 0 {
		return invalid("enterprise.input.steps", "requires a standard review with at most 24 steps")
	}
	seen := map[string]bool{}
	for i, step := range input.Steps {
		at := fmt.Sprintf("enterprise.input.steps[%d]", i)
		if !safeName.MatchString(step.ID) || seen[step.ID] {
			return invalid(at+".id", "invalid or repeated object")
		}
		role := slices.IndexFunc(roles, func(v View) bool { return v.ID == step.Role })
		if role < 0 || !slices.Contains(roles[role].Capabilities, step.Operation) || step.Operation == "submit_denied" {
			return invalid(at+".operation", "role lacks this read capability")
		}
		if step.From < 0 || step.Through < 0 || step.Through > 0 && step.Through < step.From {
			return invalid(at+".from_revision", "invalid revision window")
		}
		for j, id := range step.After {
			if !seen[id] || slices.Contains(step.After[:j], id) {
				return invalid(fmt.Sprintf("%s.after[%d]", at, j), "expected a distinct earlier dependency")
			}
		}
		for j, when := range step.When {
			if !slices.Contains([]string{"held", "withdrawn", "approved", "reapproved", "expired"}, when) || slices.Contains(step.When[:j], when) {
				return invalid(fmt.Sprintf("%s.when[%d]", at, j), "unknown or repeated business state")
			}
		}
		for j, rev := range step.Except {
			if rev < 1 || rev < step.From || step.Through > 0 && rev > step.Through || j >= 24 || slices.Contains(step.Except[:j], rev) {
				return invalid(fmt.Sprintf("%s.except_revisions[%d]", at, j), "expected a unique revision inside this step's window (up to 24)")
			}
		}
		for j, outcome := range step.Outcomes {
			if !slices.Contains([]string{"ready", "on_hold", "withdrawn", "closed"}, outcome) || slices.Contains(step.Outcomes[:j], outcome) || input.Purchase == nil {
				return invalid(fmt.Sprintf("%s.allowed_outcomes[%d]", at, j), "expected a unique purchase outcome")
			}
		}
		if step.Through > 0 && step.Through-max(1, step.From)+1 <= len(step.Except) {
			return invalid(at+".except_revisions", "all revisions in this window would be excluded")
		}
		if len(step.When) > 0 && len(step.Outcomes) > 0 && !slices.ContainsFunc(step.When, func(status string) bool {
			return slices.Contains(step.Outcomes, input.Purchase.Order(1, 1, status).Review)
		}) {
			return invalid(at+".allowed_outcomes", "no declared state permits these outcomes")
		}
		seen[step.ID] = true
	}
	return nil
}

type StepStatus struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

func (e Enterprise) reviewSteps(event BusinessEvent, record BusinessRecord, accessReceipt bool) []StepStatus {
	if len(e.Input.Steps) == 0 {
		return nil
	}
	available := map[string]bool{}
	steps := make([]StepStatus, 0, len(e.Input.Steps))
	for _, step := range e.Input.Steps {
		reason := "visible"
		switch {
		case event.Revision < step.From || step.Through != 0 && event.Revision > step.Through:
			reason = "outside_revision"
		case slices.Contains(step.Except, event.Revision):
			reason = "excluded_revision"
		case len(step.When) != 0 && !slices.Contains(step.When, event.Kind):
			reason = "state"
		case len(step.Outcomes) > 0 && (record.Purchase == nil || !slices.Contains(step.Outcomes, record.Purchase.Review)):
			reason = "outcome"
		case step.Operation == "preview" && (record.Permission != "preview_only" || event.Kind != "approved" && event.Kind != "reapproved"):
			reason = "preview_denied"
		case step.Operation == "receipt" && !accessReceipt:
			reason = "receipt_denied"
		default:
			for _, id := range step.After {
				if !available[id] {
					reason = "dependency:" + id
					break
				}
			}
		}
		available[step.ID] = reason == "visible"
		steps = append(steps, StepStatus{step.ID, reason})
	}
	return steps
}
