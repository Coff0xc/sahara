package bizsim

import (
	"strconv"
	"testing"
	"time"
)

func TestSceneScheduledIntake(t *testing.T) {
	s := replayPlan()
	s.StartUnix = time.Date(2027, 1, 1, 13, 59, 0, 0, time.UTC).Unix()
	s.TickSeconds = 60
	g := &s.Industries[5]
	g.ReviewPercent = 5
	for _, tc := range []struct {
		variant                      int
		before, after, rounds, hours string
	}{
		{1, "中班", "晚班", "4", "8"},
		{2, "早班", "中班", "1", "1"},
		{3, "晚班", "早班", "12", "24"},
	} {
		g.Variant = tc.variant
		for _, test := range []struct {
			id, key, value string
			tick           int64
		}{
			{"database-maintenance", "shift", tc.before, 0},
			{"database-maintenance", "shift", tc.after, 1},
			{"compute-gpu-allocation", "hours", tc.hours, 0},
			{"cache-hit-rate", "rounds", tc.rounds, 0},
		} {
			r, ok := s.SampleIntake(test.id, test.tick)
			if !ok || r.Fields[test.key] != test.value {
				t.Fatal(test.id, tc.variant, r.Fields[test.key])
			}
		}
	}
	// A clock policy cannot give anonymous pools, unrelated shifts or
	// synthetic prices a meaning they lack in the recipe.
	q := s.Intake(g.Group, 0, "database-maintenance")
	for _, f := range []Field{
		{Key: "shift", Options: []string{"甲班", "乙班"}},
		{Key: "pool", Options: []string{"甲池", "乙池"}},
		{Key: "rate", Min: 1, Max: 50},
		{Key: "hours", Min: 1, Max: 24},
		{Key: "rounds", Min: 1, Max: 61},
	} {
		if _, ok := q.Prefer(f); ok {
			t.Fatal("unrelated preference", f.Key)
		}
	}
}

func TestSceneSamplingWindowChangesValidation(t *testing.T) {
	s := replayPlan()
	s.TickSeconds = 60
	g := &s.Industries[5]
	g.ReviewPercent = 5
	const id = "cache-hit-rate"
	for _, variant := range []int{2, 3} {
		g.Variant = variant
		tick := int64(0)
		if s.Intake(g.Group, tick, id).Review {
			tick++
		}
		r, ok := s.SampleIntake(id, tick)
		if !ok || r.State != "planned" {
			t.Fatal(r.State)
		}
		ctx := Context{Scene: s, Tick: tick, Resource: id}
		row, code := reduceRecipe(ctx, &r, Command{Resource: id, Action: "assign", Fields: map[string]string{"interval": "10"}})
		want := 1
		if variant == 3 {
			want = 12
		}
		if code != "" || row.Fields["samples"] != strconv.Itoa(want*r.Quantity) || row.Fields["seconds"] != strconv.Itoa(want*10) {
			t.Fatal(variant, code, row.Fields)
		}
		// Same count exceeds one round but fits a longer observation.
		_, code = reduceRecipe(ctx, &row, Command{Resource: id, Action: "checkin", Fields: map[string]string{"miss": strconv.Itoa(r.Quantity + 1), "lost": "0"}})
		if (variant == 2 && code != "invalid_fields") || (variant == 3 && code != "") {
			t.Fatal(variant, code)
		}
	}
}
