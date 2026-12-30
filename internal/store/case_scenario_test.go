package store

import (
	"database/sql"
	"testing"

	"github.com/Coff0xc/sahara/internal/casework"
	"github.com/Coff0xc/sahara/internal/job"
)

func TestCaseFactScenarioVersions(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	check := func(version, want string) {
		t.Helper()
		row := db.QueryRowContext(t.Context(), `SELECT 'event','session','http',1,1000,'job_open',
			'["job_offered"]','',1,json_object('scenario_version',?)`, version)
		fact, err := scanCaseFact(row, func(gap casework.Gap) { t.Errorf("unexpected gap: %v", gap) })
		if err != nil {
			t.Fatal(err)
		}
		if fact.ScenarioVersion != want {
			t.Errorf("scenario %q projected as %q, want %q", version, fact.ScenarioVersion, want)
		}
	}
	check("job-v1", "job-v1")
	for _, domain := range job.Domains() {
		for _, suffix := range []string{"@1", "-012345abcdef@999999999"} {
			version := domain.Name + suffix
			check(version, version)
		}
	}
	for _, version := range []string{
		"custom-name@1", "job-v1@1", "shipment-review", "shipment-review@0",
		"shipment-review@01", "shipment-review@1000000000", "shipment-review@1 extra",
		"shipment-review-012345abcde@1", "shipment-review-012345ABCDEf@1",
	} {
		check(version, "unknown")
	}
}
