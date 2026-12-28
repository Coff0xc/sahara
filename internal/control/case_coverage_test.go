package control

import (
	"encoding/json"
	"testing"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/operator"
)

func TestCaseCoverageAccessAndScope(t *testing.T) {
	f := newControlFixture(t)
	record := queueCase(t, f)
	url := "/api/v1/cases/" + record.ID + "/coverage"
	analyst := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Analyst))
	auditor := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Auditor))
	for _, tc := range []struct {
		token string
		code  int
	}{{analyst, 200}, {auditor, 403}, {f.node, 401}, {f.admin, 200}} {
		result := f.request(t, "GET", url, tc.token, nil)
		if result.Code != tc.code {
			t.Fatalf("want %d, got %d", tc.code, result.Code)
		}
		if tc.code == 200 {
			var view casework.EvidenceCoverage
			if result.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(result.Body.Bytes(), &view) != nil || view.Case != record || view.Stages.Visible != 1 || len(view.Events) != 1 || view.Events[0].ID != record.Anchor {
				t.Fatal(result.Body.String())
			}
		}
	}
}
