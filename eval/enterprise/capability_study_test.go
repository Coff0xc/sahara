package main

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/swarm"
)

func TestCapabilityStudyCLI(t *testing.T) {
	call := func(request capabilityStudyRequest, expected int, response any) {
		t.Helper()
		raw, err := json.Marshal(request)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		code := runCapabilityStudy(bytes.NewReader(raw), &out, time.Time{})
		if code != expected || code == 2 && out.Len() != 0 {
			t.Fatal(request.Mode, code, expected, out.Len())
		}
		if response != nil && json.Unmarshal(out.Bytes(), response) != nil {
			t.Fatal("invalid response", request.Mode)
		}
	}
	var freeze struct {
		Registration enterprise.CapabilityStudyRegistration `json:"registration"`
		SHA          string                                 `json:"registration_sha256"`
		Private      bool                                   `json:"private_for_organizer"`
		Authorized   bool                                   `json:"field_authorized"`
	}
	req := capabilityStudyRequest{Source: "synthetic", Mode: "register", Catalog: buildCapabilityCatalog(swarm.Catalog).Digest}
	call(req, 0, &freeze)
	if !freeze.Private || freeze.Authorized || !freeze.Registration.Eligible || freeze.SHA != capabilityDigest(freeze.Registration) || len(freeze.Registration.Tasks) != 60 {
		t.Fatal("invalid synthetic registration")
	}
	t.Log("catalog", req.Catalog, "calendar", freeze.Registration.Calendar, "registration", freeze.SHA)
	req.Mode, req.Registration = "prepare", freeze.SHA
	call(req, 2, nil)
	for i, v := range freeze.Registration.Tasks {
		req.Checks = append(req.Checks, enterprise.CapabilityStudyCheck{Revision: v.Revision, Unit: i + 1, Decision: "reviewed_synthetic", Evidence: capabilityDigest([]string{"local-test-only", v.Revision})})
	}
	// This earlier lab registration did not include either task prompt.
	req.Registration = "da46c02833bcad8117f7b8cefe60188aea8b07bfd28dd5e99a3cd9bc0effb2dd"
	call(req, 2, nil)
	req.Registration = freeze.SHA
	var key struct {
		Study      enterprise.CapabilityStudy `json:"study"`
		SHA        string                     `json:"study_sha256"`
		Private    bool                       `json:"private_for_organizer"`
		Authorized bool                       `json:"field_authorized"`
	}
	call(req, 0, &key)
	if !key.Private || key.Authorized || capabilityDigest(key.Study) != key.SHA {
		t.Fatal("private allocation")
	}
	req.Checks, req.Registration = nil, ""
	first := 1
	req.Mode, req.Study, req.Pin, req.Slot = "sheet", &key.Study, key.SHA, &first
	sheet := map[string]any{}
	call(req, 0, &sheet)
	if len(sheet) != 7 || sheet["a"] == nil || sheet["b"] == nil || sheet["ticket"] != key.Study.Frame.Pairs[0].Ticket ||
		sheet["task"] != freeze.Registration.Tasks[key.Study.Assignment[0]-1].Task {
		t.Fatal("sheet fields")
	}
	for _, word := range []string{"calendar", "chain", "source", "checks", "review_sha256", "reference_position", "field_authorized", "task_by_slot", "study_sha256"} {
		if _, present := sheet[word]; present {
			t.Fatal("unblinded metadata", word)
		}
	}
	req.Mode, req.Slot = "score", nil
	call(req, 2, nil)
	votes := []enterprise.CapabilityStudyVote{}
	req.Votes = &votes
	var result enterprise.CapabilityStudyReview
	call(req, 0, &result)
	if len(result.Lines) != 2 || len(result.Blocks) != 4 || result.Lines[0].Missing != 30 || result.Lines[0].Accuracy != nil || result.Study != key.SHA || result.Registration != freeze.SHA {
		t.Fatal("imputed synthetic votes")
	}
	votes = append(votes, enterprise.CapabilityStudyVote{CapabilityVote: enterprise.CapabilityVote{Ticket: sheet["ticket"].(string), Slot: first, Choice: "unknown", Completion: "both"}, Unit: key.Study.Assignment[0], Blind: true})
	call(req, 0, &result)
	if result.Lines[0].Unknown+result.Lines[1].Unknown != 1 || result.Equivalent || result.FieldAuthorized || result.VerifiedReference || result.VerifiedIndependentReviewers != 0 {
		t.Fatal("unknown vote or improper authorization")
	}
	votes[0].Blind = false
	call(req, 2, nil)
	votes[0].Blind = true
	req.Pin = freeze.SHA
	call(req, 2, nil)
	req.Pin = key.SHA
	req.Catalog = strings.Repeat("0", 64)
	call(req, 2, nil)
}

func TestCapabilityStudyCLIClosedInput(t *testing.T) {
	for _, raw := range []string{
		`{"source":"field","mode":"register"}`,
		`{"source":"synthetic","mode":"register","field_authorized":true}`,
		`{"source":"synthetic","mode":"register","catalog_sha256":"","client_url":"https://example.invalid"}`,
		`{"source":"synthetic","mode":"prepare","checks":[{"Unit":1,"unit":2}]}`,
		`{"source":"synthetic","mode":"score","votes":[{"blind":false,"blind":true}]}`,
		`{"source":"synthetic","mode":"score","votes":null}`,
		`{"source":"synthetic","mode":"score","votes":[{"reviewer_name":"private"}]}`,
		`{"source":"synthetic","mode":"score"}{}`,
		strings.Repeat(" ", 1<<20) + "{}",
	} {
		var req capabilityStudyRequest
		if !strings.Contains(raw, `"source":"field"`) && enterprise.ReadSyntheticBatch(strings.NewReader(raw), &req) == nil {
			t.Fatal("accepted unexpected study input")
		}
		var out bytes.Buffer
		if runCapabilityStudy(strings.NewReader(raw), &out, time.Time{}) != 2 || out.Len() != 0 {
			t.Fatal("accepted an unauthorized or malformed study")
		}
	}
}

func BenchmarkCapabilityStudyCLIRegister(b *testing.B) {
	raw, _ := json.Marshal(capabilityStudyRequest{Source: "synthetic", Mode: "register", Catalog: buildCapabilityCatalog(swarm.Catalog).Digest})
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if runCapabilityStudy(bytes.NewReader(raw), io.Discard, time.Time{}) != 0 {
			b.Fatal("registration")
		}
	}
}
