package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/swarm"
)

type capabilityResource struct {
	ID       string  `json:"id"`
	Group    string  `json:"group"`
	Snapshot string  `json:"snapshot"`
	Shared   string  `json:"shared_revision"`
	Receipt  string  `json:"receipt"`
	Client   string  `json:"client_status"`
	Version  *string `json:"verified_client_version"`
	Digest   string  `json:"content_sha256"`
}
type capabilityCatalog struct {
	Format          string                           `json:"format"`
	Source          string                           `json:"source"`
	Authorized      bool                             `json:"field_authorized"`
	GroupCount      int                              `json:"groups"`
	ResourceCount   int                              `json:"resources"`
	Rendered        int                              `json:"rendered_variants"`
	VerifiedClients int                              `json:"verified_clients"`
	Methods         []string                         `json:"required_http_methods"`
	Operations      []enterprise.CapabilityOperation `json:"required_steps"`
	Rows            []capabilityResource             `json:"matrix"`
	Failures        []string                         `json:"failed_resources"`
	Baseline        bool                             `json:"baseline_matches"`
	Digest          string                           `json:"catalog_sha256"`
	Cases           []enterprise.CapabilityCase      `json:"synthetic_cases,omitempty"`
}

func capabilityDigest(v any) string {
	raw, _ := json.Marshal(v)
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}

// Exercise the same six renderers as the local sensor without a listener,
// a client or a claim that any route has been deployed.
func capabilitySnapshot(body, lang string) bool {
	var rows []struct {
		Snapshot struct{ Language, Sector, Access string } `json:"snapshot"`
	}
	if len(body) == 0 || canonical.ValidateUniqueJSONKeys([]byte(body)) != nil {
		return false
	}
	if body[0] != '[' {
		body = "[" + body + "]"
	}
	if json.Unmarshal([]byte(body), &rows) != nil || len(rows) == 0 {
		return false
	}
	for _, row := range rows {
		s := row.Snapshot
		if s.Language != lang || s.Access == "" || s.Sector == "" {
			return false
		}
	}
	return true
}

func buildCapabilityCatalog(services []swarm.Service) capabilityCatalog {
	c := capabilityCatalog{Format: enterprise.CapabilityFormat, Source: "synthetic", Methods: []string{"GET", "HEAD"},
		Operations: enterprise.CapabilityOperations(), Failures: []string{}}
	groups, ids, paths := map[string]int{}, map[string]int{}, map[string]int{}
	for _, item := range services {
		groups[item.Group]++
		ids[item.ID]++
		paths[item.Path]++
	}
	purchase := map[string]string{}
	for _, s := range job.PurchaseSteps() {
		purchase[s.ID] = s.Operation
	}
	dynamic, receipts := 0, 0
	for _, item := range services {
		r := capabilityResource{ID: item.ID, Group: item.Group, Snapshot: "verified_local", Shared: "unverified", Receipt: "unverified", Client: "unverified"}
		lookup, ok := swarm.Lookup(item.ID)
		valid := ok && lookup == item && item.ID != "" && item.Group != "" && item.ZH != "" && item.EN != "" &&
			ids[item.ID] == 1 && paths[item.Path] == 1 && strings.HasPrefix(item.Path, "/") && json.Valid([]byte(item.Body))
		content := []string{item.ID, item.Group, item.Path, item.ZH, item.EN, item.Body}
		for _, lang := range []string{"zh", "en", "ja", "es", "fr", "de"} {
			body := swarm.Render(item, lang)
			if capabilitySnapshot(body, lang) {
				c.Rendered++
			} else {
				valid = false
			}
			content = append(content, body)
		}
		r.Digest = capabilityDigest(content)
		if swarm.IsPurchaseService(item.ID) {
			dynamic++
			if purchase[item.ID] == "" {
				valid = false
			}
			r.Shared = "requires_bound_purchase_scenario"
			if purchase[item.ID] == "receipt" {
				r.Receipt = "requires_bound_purchase_scenario"
				receipts++
			}
		}
		if !valid {
			r.Snapshot, r.Shared, r.Receipt = "failed", "unverified", "unverified"
			c.Failures = append(c.Failures, r.ID)
		}
		c.Rows = append(c.Rows, r)
	}
	slices.SortFunc(c.Rows, func(a, b capabilityResource) int { return strings.Compare(a.ID, b.ID) })
	slices.Sort(c.Failures)
	c.GroupCount, c.ResourceCount = len(groups), len(services)
	extended := swarm.GroupNames()
	c.Baseline = len(services) == 1057 && len(groups) == 91 && len(extended) == 86 && dynamic == 5 && receipts == 1 &&
		len(c.Failures) == 0 && c.Rendered == 1057*6 && len(c.Operations) == 9
	for id := range extended {
		if groups[id] != 12 {
			c.Baseline = false
		}
	}
	for id, n := range map[string]int{"identity": 4, "office": 4, "business": 6, "platform": 5, "data": 6} {
		if groups[id] != n {
			c.Baseline = false
		}
	}
	c.Digest = capabilityDigest(c)
	return c
}

type capabilityRequest struct {
	Source  string                      `json:"source"`
	Mode    string                      `json:"mode"`
	Catalog string                      `json:"catalog_sha256,omitempty"`
	PerLine int                         `json:"per_line,omitempty"`
	Frame   *enterprise.CapabilityFrame `json:"frame,omitempty"`
	Pin     string                      `json:"frame_sha256,omitempty"`
	Slot    int                         `json:"slot,omitempty"`
	Votes   []enterprise.CapabilityVote `json:"votes,omitempty"`
}

func runCapability(in io.Reader, out io.Writer, _ time.Time) int {
	var req capabilityRequest
	if enterprise.ReadSyntheticBatch(in, &req) != nil || req.Source != "synthetic" {
		return 2
	}
	c := buildCapabilityCatalog(swarm.Catalog)
	if req.Mode != "catalog" && (!c.Baseline || req.Catalog != c.Digest) {
		return 2
	}
	status := 0
	var response any
	switch req.Mode {
	case "catalog":
		if req.Frame != nil || req.Pin != "" || req.PerLine != 0 || req.Slot != 0 || req.Votes != nil {
			return 2
		}
		cases, err := enterprise.CapabilityCases()
		if err != nil {
			return 2
		}
		c.Cases = cases
		if !c.Baseline || len(cases) != 12 || req.Catalog != "" && req.Catalog != c.Digest {
			status = 1
		}
		for _, x := range cases {
			if !x.Passed {
				status = 1
			}
		}
		response = c
	case "prepare":
		if req.Frame != nil || req.Pin != "" || req.Slot != 0 || req.Votes != nil {
			return 2
		}
		frame, pin, err := enterprise.FreezeCapability(c.Digest, req.PerLine)
		if err != nil {
			return 2
		}
		response = map[string]any{"frame": frame, "frame_sha256": pin, "private_for_organizer": true}
	case "sheet":
		if req.Frame == nil || req.PerLine != 0 || req.Votes != nil {
			return 2
		}
		sheet, err := req.Frame.Sheet(c.Digest, req.Pin, req.Slot)
		if err != nil {
			return 2
		}
		response = sheet
	case "score":
		if req.Frame == nil || req.PerLine != 0 || req.Slot != 0 || req.Votes == nil {
			return 2
		}
		report, err := req.Frame.Score(c.Digest, req.Pin, req.Votes)
		if err != nil {
			return 2
		}
		response = report
	default:
		return 2
	}
	if json.NewEncoder(out).Encode(response) != nil {
		return 2
	}
	return status
}
