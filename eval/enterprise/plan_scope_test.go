package main

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/enterprise"
)

func TestScopeStrictMetadata(t *testing.T) {
	raw, err := os.ReadFile("scope.synthetic.json")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var frozen enterprise.Scope
	if err = json.Unmarshal(raw, &frozen); err != nil {
		t.Fatal(err)
	}
	previous, _ := json.Marshal(frozen)
	for _, tc := range []struct{ name, find, replace string }{
		{"alias", `"revision": 1`, `"REVISION": 2, "revision": 1`},
		{"alternate_spelling", `"revision": 1`, `"Revision": 1`},
		{"nested_alias", `"burst_events": 0`, `"burst_events": 0, "BURST_EVENTS": 0`},
		{"nested_duplicate", `"burst_events": 0`, `"burst_events": 0, "burst_events": 0`},
		{"escaped_duplicate", `"burst_events": 0`, `"burst_events": 0, "\u0062urst_events": 0`},
		{"unknown_nested", `"burst_events": 0`, `"burst_events": 0, "operator_email": "forbidden"`},
		{"absent_burst", `"burst_events": 0,`, ``},
		{"null_burst", `"burst_events": 0`, `"burst_events": null`},
		{"override", `"approval_ref": "synthetic-1"`, `"approval_ref": "synthetic-1", "field_authorized": true`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := strings.Replace(string(raw), tc.find, tc.replace, 1)
			var result bytes.Buffer
			if bad == string(raw) || run(strings.NewReader(bad), &result, now) != 2 || result.Len() != 0 {
				t.Fatal("accepted or exposed rejected data")
			}
			if err := json.Unmarshal([]byte(bad), &frozen); err == nil {
				t.Fatal("permissive direct decode")
			}
			if check, _ := json.Marshal(frozen); !bytes.Equal(previous, check) {
				t.Fatal("failed import changed previous scope")
			}
		})
	}
	expected, err := frozen.Check(now)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if run(bytes.NewReader(previous), &buf, now) != 0 {
		t.Fatal(buf.String())
	}
	var actual struct {
		Sites      []enterprise.ScopeReport `json:"sites"`
		Authorized *bool                    `json:"field_authorized"`
	}
	if err := json.Unmarshal(buf.Bytes(), &actual); err != nil || !reflect.DeepEqual(actual.Sites, expected) || actual.Authorized == nil || *actual.Authorized {
		t.Fatal(actual, err)
	}
	if run(bytes.NewReader(raw), &buf, frozen.Sites[0].ValidUntil) != 1 {
		t.Fatal("scope valid at expiry")
	}
}

func TestPlanConfigurationAndWireParity(t *testing.T) {
	f, now, resources := planFixture(t)
	cfg := config.Defaults()
	cfg.EnterpriseSite = f.Request.Key()
	cfg.EnterpriseZones = "business,office,dmz"
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"dmz,dmz", "dmz,", "office,UNKNOWN", "dmz, office", "office/site"} {
		cfg.EnterpriseZones = invalid
		if err := cfg.Validate(); err == nil {
			t.Fatal(invalid)
		}
	}
	cfg.EnterpriseZones = "office"
	cfg.EnterpriseSite = ""
	if err := cfg.Validate(); err == nil {
		t.Fatal("zones without site")
	}
	expected, err := enterprise.CompilePlan(f.Request, f.Directory, resources, now)
	if err != nil || !expected.ValidFor(f.Directory) {
		t.Fatal(expected, err)
	}
	encoded, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if runPlan(bytes.NewReader(encoded), &out, now) != 0 {
		t.Fatal(out.String())
	}
	var actual enterprise.PlanPreview
	if err := enterprise.Decode(&out, &actual); err != nil || !reflect.DeepEqual(expected, actual) || !actual.ValidFor(f.Directory) {
		t.Fatal("wire result differs from compiler", actual, err)
	}
	if runPlan(bytes.NewReader(encoded), &out, f.Request.Profile.Until) != 1 {
		t.Fatal("plan valid at expiry")
	}
	for _, tc := range []struct{ find, replace string }{
		{`"plan_revision":2,`, ``},
		{`"slots":4`, `"slots":4,"s\u006cots":1`},
		{`"profile":`, `"ignored":1,"profile":`},
		{`"profile":`, `"PROFILE":`},
		{`"expires_at":`, `"EXPIRES_AT":`},
		{`"capabilities":`, `"field_authorized":true,"capabilities":`},
	} {
		invalid := strings.Replace(string(encoded), tc.find, tc.replace, 1)
		out.Reset()
		if invalid == string(encoded) || runPlan(strings.NewReader(invalid), &out, now) != 2 || out.Len() != 0 {
			t.Fatal(tc.find)
		}
	}
}
