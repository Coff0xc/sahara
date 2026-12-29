package enterprise

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/operator"
)

const DraftTemplate = "synthetic-materials-v1"

var ErrDraft = errors.New("invalid synthetic draft or decision")

// Trusted private lab configuration, separate from every model message.
type DraftAuthority struct {
	Local      *DraftModel      `json:"local_model,omitempty"`
	Format     string           `json:"format"`
	Binding    Binding          `json:"binding"`
	Calendar   string           `json:"calendar_sha256"`
	Template   string           `json:"template_version"`
	Publisher  operator.Account `json:"publisher"`
	Reviewer   string           `json:"reviewer"`
	MaxCalls   int              `json:"max_selector_calls"`
	UnitMicros int64            `json:"unit_cost_micros"`
	MaxMicros  int64            `json:"max_cost_micros"`
	TimeoutMS  int              `json:"timeout_ms"`
	Automatic  bool             `json:"automatic"`
	Allowed    []string         `json:"allowed_actions"`
	Operations int              `json:"operation_budget"`
	Retries    int              `json:"retry_limit"`
	Cooldown   int              `json:"cooldown_seconds"`
}

// Only a local ordinal and typed synthetic values reach the selector. No
// addresses, calendar identifiers, operator metadata or raw observations.
type DraftPrompt struct {
	Industry   string `json:"industry"`
	Language   string `json:"language"`
	Template   string `json:"template"`
	Reference  int    `json:"reference"`
	Date       string `json:"date"`
	Amount     int    `json:"amount_cny,omitempty"`
	Department string `json:"department"`
}

type DraftChoice struct {
	DraftPrompt
	Purpose string `json:"purpose"`
}

type DraftSelector func(context.Context, DraftPrompt) ([]byte, error)

type DraftDocument struct {
	Choice      DraftChoice `json:"choice"`
	Object      string      `json:"object_id"`
	Revision    string      `json:"revision_sha256"`
	Inventory   string      `json:"inventory_sha256"`
	Edition     int         `json:"edition"`
	Order       string      `json:"order_number,omitempty"`
	Warehouse   string      `json:"warehouse,omitempty"`
	Units       int         `json:"units,omitempty"`
	UnitCNY     int         `json:"unit_cny,omitempty"`
	Department  string      `json:"department_name"`
	Title       string      `json:"title"`
	Text        string      `json:"text"`
	Source      string      `json:"source"`
	RejectedSHA string      `json:"rejected_sha256,omitempty"`
}

type DraftBatch struct {
	ModelRevision string          `json:"model_revision_sha256,omitempty"`
	Format        string          `json:"format"`
	Binding       Binding         `json:"binding"`
	Calendar      string          `json:"calendar_sha256"`
	Template      string          `json:"template_version"`
	Generator     string          `json:"generator_version"`
	Policy        string          `json:"policy_sha256"`
	Parent        string          `json:"parent_sha256,omitempty"`
	Calls         int             `json:"selector_calls"`
	Accepted      int             `json:"first_pass"`
	Edits         int             `json:"review_edits"`
	Estimated     int64           `json:"estimated_cost_micros"`
	Measured      *int64          `json:"measured_cost_micros"`
	Documents     []DraftDocument `json:"documents"`
}

type DraftEntry struct {
	SHA    string     `json:"sha256"`
	State  string     `json:"state"`
	Review string     `json:"approval_ref,omitempty"`
	Batch  DraftBatch `json:"batch"`
}

type DraftEdit struct {
	Index   int    `json:"index"`
	Purpose string `json:"purpose"`
}

func (e *DraftEdit) UnmarshalJSON(raw []byte) error {
	type wire DraftEdit
	var candidate wire
	if !strictMaterial(raw, &candidate) {
		return ErrDraft
	}
	*e = DraftEdit(candidate)
	return nil
}

// Distinct scheduled, approved revisions. Translations refer to exactly
// the same two objects and the same frozen business facts.
func draftInputs(p CalendarPackage) ([]DraftDocument, error) {
	var docs []DraftDocument
	for _, obj := range p.Objects {
		if obj.Input.Industry != "software" || obj.Inventory.Validate(p.Binding.Site) != nil {
			return nil, ErrDraft
		}
		view := obj.Inventory.WorkflowState()
		if view == nil || !view.ReadMetadata || !view.PreviewObject || !view.UpstreamReady {
			return nil, ErrDraft
		}
		for _, lang := range []string{"zh-CN", "en"} {
			n := 0
			for _, r := range p.History {
				if r.ObjectID != obj.ID || r.Template != obj.Template || r.Status != "approved" {
					continue
				}
				prompt := DraftPrompt{Industry: obj.Input.Industry, Language: lang, Template: obj.Template, Reference: r.Revision, Department: "release"}
				for _, day := range p.Days {
					if !r.EffectiveAt.Before(day.Start) && r.EffectiveAt.Before(day.End) {
						prompt.Date = day.Date
						break
					}
				}
				if prompt.Date == "" {
					return nil, ErrDraft
				}
				doc := DraftDocument{Object: r.ObjectID, Revision: r.SHA256, Inventory: obj.Inventory.SHA256, Edition: r.Edition}
				if obj.Template == "purchase-review" {
					f := obj.Input.Purchase
					if f == nil || f.Validate(obj.Template) != nil || r.Purchase == nil || *r.Purchase != *f.Order(r.Edition, r.Revision, r.Status) {
						return nil, ErrDraft
					}
					prompt.Amount = r.Purchase.Amount
					prompt.Department = "purchasing"
					doc.Order, doc.Warehouse = r.Purchase.Number, r.Purchase.Warehouse
					doc.Units, doc.UnitCNY = r.Purchase.Units, f.UnitCNY
				} else if obj.Template != "artifact-search" || r.Purchase != nil {
					return nil, ErrDraft
				}
				doc.Choice = DraftChoice{prompt, "summary"}
				docs = append(docs, doc)
				n++
				if n == 25 {
					break
				}
			}
			if n != 25 {
				return nil, ErrDraft
			}
		}
	}
	if len(docs) != 100 {
		return nil, ErrDraft
	}
	return docs, nil
}

// Closed vocabulary in both languages. Free prose and instructions have no
// storage slot. A model cannot select a status or calculate a new amount.
func renderDraft(d DraftDocument) (DraftDocument, error) {
	c := d.Choice
	if c.Purpose != "summary" && c.Purpose != "cross_check" {
		return d, ErrDraft
	}
	zh := c.Language == "zh-CN"
	label := func(a, b string) string {
		if zh {
			return a
		}
		return b
	}
	if c.Template == "purchase-review" {
		d.Department = label("合成采购处", "Synthetic Purchasing")
		d.Title = label("采购复核单", "Purchase review")
		d.Text = fmt.Sprintf(label("采购单 %s 为 %s 预留 %d 件，单价 %d 元，合计占用预算 %d 元。",
			"Order %s reserves stock for %s. The %d units at CNY %d each account for CNY %d of the budget."),
			d.Order, d.Warehouse, d.Units, d.UnitCNY, c.Amount)
		if c.Purpose == "cross_check" {
			d.Text += label("本单用于核对仓储预留和采购登记。", " This note reconciles the warehouse reservation with the order.")
		}
	} else {
		d.Department = label("合成制品组", "Synthetic Release Engineering")
		d.Title = label("版本目录摘录", "Release catalogue extract")
		d.Text = fmt.Sprintf(label("第 %d 版制品关联目录修订 %d。", "Release %d is linked to catalogue revision %d."), d.Edition, c.Reference)
		if c.Purpose == "cross_check" {
			d.Text += label("本摘录用于核对制品与归档副本。", " This extract compares the release with its archive copy.")
		}
	}
	d.Title += fmt.Sprintf(" · %s · #%d", c.Date, c.Reference)
	return d, nil
}

func strictMaterial(raw []byte, v any) bool {
	var shape any
	if Decode(bytes.NewReader(raw), v) != nil || json.Unmarshal(raw, &shape) != nil || !metadataKeys(shape, false) {
		return false
	}
	// Matching the marshalled shape also rejects omitted zero-valued fields.
	encoded, err := json.Marshal(v)
	if err != nil {
		return false
	}
	var expected any
	return json.Unmarshal(encoded, &expected) == nil && digest(shape) == digest(expected)
}

func callLocal(ctx context.Context, timeout int, call func(context.Context) ([]byte, error)) ([]byte, string) {
	child, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Millisecond)
	defer cancel()
	type answer struct {
		raw []byte
		err error
	}
	result := make(chan answer, 1)
	go func() {
		defer func() {
			if recover() != nil {
				result <- answer{err: ErrDraft}
			}
		}()
		raw, err := call(child)
		result <- answer{raw, err}
	}()
	select {
	case <-child.Done():
		return nil, "timeout"
	case a := <-result:
		if child.Err() != nil || errors.Is(a.err, context.DeadlineExceeded) {
			return nil, "timeout"
		}
		if a.err != nil {
			return nil, "offline"
		}
		if len(a.raw) > 4096 {
			return nil, "oversized"
		}
		return a.raw, "selector"
	}
}

func makeDraft(ctx context.Context, p CalendarPackage, g DraftAuthority, policy string, selector DraftSelector) (DraftBatch, error) {
	docs, err := draftInputs(p)
	if err != nil {
		return DraftBatch{}, err
	}
	b := DraftBatch{Format: "sahara-draft-v1", Binding: p.Binding, Calendar: p.SHA256, Policy: policy,
		Template: DraftTemplate, Generator: "template-only", Documents: docs}
	fallback := "disabled"
	if selector != nil {
		b.Generator = "synthetic-selector-v1"
	}
	for i, d := range docs {
		if ctx.Err() != nil {
			return DraftBatch{}, ctx.Err()
		}
		d.Source = fallback
		if selector != nil {
			if b.Calls >= g.MaxCalls || b.Estimated+g.UnitMicros > g.MaxMicros {
				d.Source = "budget"
			} else {
				b.Calls++
				b.Estimated += g.UnitMicros
				pick, prompt := selector, d.Choice.DraftPrompt
				raw, source := callLocal(ctx, g.TimeoutMS, func(ctx context.Context) ([]byte, error) { return pick(ctx, prompt) })
				d.Source = source
				if source == "selector" {
					var choice DraftChoice
					if !strictMaterial(raw, &choice) || choice.DraftPrompt != d.Choice.DraftPrompt || !slices.Contains([]string{"summary", "cross_check"}, choice.Purpose) {
						hash := sha256.Sum256(raw)
						d.Source, d.RejectedSHA = "invalid", hex.EncodeToString(hash[:])
					} else {
						d.Choice = choice
						b.Accepted++
					}
				} else {
					// Open the circuit for this batch after a provider failure.
					fallback = source
					selector = nil
				}
			}
		}
		b.Documents[i], err = renderDraft(d)
		if err != nil {
			return DraftBatch{}, err
		}
	}
	return b, ctx.Err()
}

func validateDraft(p CalendarPackage, b DraftBatch) error {
	facts, err := draftInputs(p)
	if err != nil || b.Format != "sahara-draft-v1" || b.Binding != p.Binding || b.Calendar != p.SHA256 || b.Template != DraftTemplate ||
		!calendarDigest(b.Policy) || len(b.Documents) != len(facts) || b.Measured != nil || b.Estimated < 0 ||
		b.Calls < 0 || b.Calls > len(facts) || b.Accepted > b.Calls || b.Edits < 0 || b.Edits > 25 ||
		(b.Edits == 0 && b.Parent != "") || (b.Edits > 0 && !calendarDigest(b.Parent)) ||
		!slices.Contains([]string{"template-only", "synthetic-selector-v1", modelRanker}, b.Generator) ||
		(b.Generator == modelRanker && (!calendarDigest(b.ModelRevision) || b.ModelRevision == strings.Repeat("0", 64))) || (b.Generator != modelRanker && b.ModelRevision != "") {
		return ErrDraft
	}
	accepted := 0
	for i, f := range facts {
		d := b.Documents[i]
		if d.Choice.DraftPrompt != f.Choice.DraftPrompt || !slices.Contains([]string{"selector", "invalid", "disabled", "budget", "offline", "timeout", "oversized"}, d.Source) {
			return ErrDraft
		}
		if d.Source == "selector" {
			accepted++
		}
		if d.Source == "invalid" && !calendarDigest(d.RejectedSHA) || d.Source != "invalid" && d.RejectedSHA != "" {
			return ErrDraft
		}
		f.Source, f.RejectedSHA, f.Choice.Purpose = d.Source, d.RejectedSHA, d.Choice.Purpose
		expected, err := renderDraft(f)
		if err != nil || d != expected {
			return ErrDraft
		}
	}
	if accepted != b.Accepted {
		return ErrDraft
	}
	return nil
}
