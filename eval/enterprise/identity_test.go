package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
)

func TestIdentityCLI(t *testing.T) {
	var sample, report bytes.Buffer
	if runIdentity(strings.NewReader(`{"mode":"sample","source":"synthetic"}`), &sample, time.Now()) != 0 {
		t.Fatal("sample")
	}
	if runIdentity(strings.NewReader(sample.String()), &report, time.Now()) != 0 || !json.Valid(report.Bytes()) || !strings.Contains(report.String(), `"allowed_reads":5`) {
		t.Fatal("replay")
	}
	for _, extra := range []string{`"domain":"corp.invalid"`, `"password":"synthetic"`, `"oidc":true`, `"issuer":"synthetic"`, `"domain_trust":false`, `"Member":3`, `"id":77`, `"real_name":"synthetic"`} {
		invalid := strings.Replace(sample.String(), `"id":1`, `"id":1,`+extra, 1)
		var out bytes.Buffer
		if runIdentity(strings.NewReader(invalid), &out, time.Now()) != 2 || out.Len() != 0 {
			t.Fatal("external or malformed field accepted")
		}
	}
}

func TestIdentityReviewCLI(t *testing.T) {
	batch := enterprise.SyntheticIdentityBatch()
	current, err := enterprise.ReplayIdentity(batch)
	if err != nil {
		t.Fatal(err)
	}
	req := struct {
		enterprise.IdentityBatch
		Review *enterprise.IdentityReviewRequest `json:"review,omitempty"`
	}{batch, &enterprise.IdentityReviewRequest{
		Approved: enterprise.IdentityCheckpoint{Count: 11, Head: current.History[10].Digest},
		Current:  enterprise.IdentityCheckpoint{Count: 16, Head: current.Head},
		ReadID:   11, AsOf: batch.Events[15].At,
	}}
	encode := func() string {
		b, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	mixed := encode()
	req.Mode = "review"
	valid := encode()
	var out bytes.Buffer
	var result enterprise.IdentityReviewReport
	if runIdentity(strings.NewReader(valid), &out, time.Now()) != 0 || json.Unmarshal(out.Bytes(), &result) != nil ||
		result.Authorized || result.CurrentStatus != "revoked" || result.EndedBy != 12 ||
		strings.Contains(out.String(), "object_revision") || strings.Contains(out.String(), "calendar_sha256") {
		t.Fatal("review result", out.String())
	}
	req.Review = nil
	for _, invalid := range []string{mixed, encode(), strings.Replace(valid, `"read_id":11`, `"read_id":2,"read_id":11`, 1),
		strings.Replace(valid, `"read_id":11`, `"issuer":"synthetic","read_id":11`, 1),
		strings.Replace(valid, `"count":16`, `"count":11`, 1)} {
		out.Reset()
		if runIdentity(strings.NewReader(invalid), &out, time.Now()) != 2 || out.Len() != 0 {
			t.Fatal("unverified review")
		}
	}
}
