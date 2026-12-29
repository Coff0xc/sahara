package federation

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/storage"
)

var ErrSummary = errors.New("unverified or out-of-scope regional summary")

// Summary is a closed field list for transfer. Counts use the same reporting
// window and denominator. Queue age is omitted when it was not recorded.
// This type never embeds telemetry, arbitrary labels, evidence or model input.
type Summary struct {
	enterprise.Binding
	Stream          string    `json:"site_stream"`
	From            time.Time `json:"from"`
	Until           time.Time `json:"until"`
	Generated       time.Time `json:"generated_at"`
	Heartbeat       time.Time `json:"heartbeat_at"`
	Revision        int       `json:"revision"`
	Previous        string    `json:"previous_sha256,omitempty"`
	ActualRevision  int       `json:"actual_revision"`
	TargetRevision  int       `json:"target_revision"`
	Registered      int       `json:"registered_nodes"`
	Healthy         int       `json:"healthy_nodes"`
	Requests        int64     `json:"requests"`
	Rejected        int64     `json:"rejected"`
	QueueAgeSeconds *int64    `json:"queue_age_seconds,omitempty"`
}

type SignedSummary struct {
	Summary   Summary `json:"summary"`
	Digest    string  `json:"sha256"`
	Signature string  `json:"signature"`
}

// The expected roster and lineage pins are read from a local, independently
// supplied file. Do not take the roster from signed summary input.
type SummarySite struct {
	enterprise.Binding
	Lineage       string `json:"lineage_id"`
	RetentionDays int    `json:"retention_days"`
	MaxAgeSeconds int64  `json:"max_age_seconds"`
}

type SummaryWindow struct {
	Tenant string        `json:"tenant_id"`
	From   time.Time     `json:"from"`
	Until  time.Time     `json:"until"`
	Sites  []SummarySite `json:"sites"`
}

type SummaryRow struct {
	enterprise.Binding
	Status string   `json:"status"`
	Data   *Summary `json:"data,omitempty"`
}

type SummaryReview struct {
	Tenant      string       `json:"tenant_id"`
	From        time.Time    `json:"from"`
	Until       time.Time    `json:"until"`
	Sites       []SummaryRow `json:"sites"`
	Duplicates  int          `json:"duplicates"`
	Corrections int          `json:"corrections"`
}

func ReadSummaryWindow(path string) (SummaryWindow, error) {
	var result SummaryWindow
	f, err := storage.OpenPrivate(path)
	if err != nil {
		return result, ErrSummary
	}
	defer f.Close()
	var obj map[string]any
	if !readSummaryJSON(f, &result, &obj) {
		return SummaryWindow{}, ErrSummary
	}
	return result, nil
}

func ReadSignedSummaries(in io.Reader) ([]SignedSummary, error) {
	var result []SignedSummary
	var items []map[string]any
	if !readSummaryJSON(in, &result, &items) || result == nil || len(result) > 1024 {
		return nil, ErrSummary
	}
	// A missing count is not a measurement of zero. Refuse an incomplete
	// envelope even if decoding omitted fields would recreate signed bytes.
	for _, item := range items {
		body, ok := item["summary"].(map[string]any)
		if !ok {
			return nil, ErrSummary
		}
		for _, field := range []string{"actual_revision", "target_revision", "registered_nodes", "healthy_nodes", "requests", "rejected"} {
			if _, ok := body[field]; !ok {
				return nil, ErrSummary
			}
		}
		if v, ok := body["previous_sha256"]; ok && v == "" {
			return nil, ErrSummary
		}
	}
	return result, nil
}

func readSummaryJSON(in io.Reader, out any, tree any) bool {
	raw, err := io.ReadAll(io.LimitReader(in, (1<<20)+1))
	if err != nil || enterprise.Decode(bytes.NewReader(raw), out) != nil || json.Unmarshal(raw, tree) != nil {
		return false
	}
	var check func(any) bool
	check = func(item any) bool {
		switch p := item.(type) {
		case nil:
			return false
		case map[string]any:
			for k, v := range p {
				if !keyPattern.MatchString(k) || !check(v) {
					return false
				}
			}
		case []any:
			for _, v := range p {
				if !check(v) {
					return false
				}
			}
		}
		return true
	}
	switch p := tree.(type) {
	case *map[string]any:
		return *p != nil && check(*p)
	case *[]map[string]any:
		for _, item := range *p {
			if !check(item) {
				return false
			}
		}
		return *p != nil
	}
	return false
}
