package store

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNotificationRoutingWindowsAndIndependentFilters(t *testing.T) {
	ctx := t.Context()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "control.db"), strings.Repeat("a", 48))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	policy := NotificationPolicy{Template: "webhook", Kinds: []string{"alert.raised", "agent.assessment", "decoy.hit"}, MinimumSeverity: "medium", MinimumAgentRisk: 35, WindowSeconds: 60, MuteFrom: 3000, MuteUntil: 3010}
	descriptor := func(p NotificationPolicy) string {
		return NotificationRoute{Origin: "https://synthetic.invalid", Fingerprint: strings.Repeat("a", 64), Policy: &p}.Encode()
	}
	other := policy
	other.Kinds = []string{"alert.raised"}
	other.MinimumSeverity = "high"
	other.WindowSeconds, other.MuteFrom, other.MuteUntil = 0, 0, 0
	if _, err := db.DB.Exec(`INSERT INTO connectors VALUES('one','A',?,'fixture','active',2,1,1),('two','B',?,'fixture','active',2,1,1)`, descriptor(policy), descriptor(other)); err != nil {
		t.Fatal(err)
	}
	type sample struct {
		kind   string
		detail map[string]any
	}
	high := sample{"alert.raised", map[string]any{"sensor_id": "synthetic", "severity": "high"}}
	medium := sample{"alert.raised", map[string]any{"sensor_id": "synthetic", "severity": "medium"}}
	otherSensor := sample{"alert.raised", map[string]any{"sensor_id": "other", "severity": "high"}}
	agent := sample{"agent.assessment", map[string]any{"node_id": "synthetic", "risk": 60, "decision": "sample"}}
	distinctScore := sample{"agent.assessment", map[string]any{"node_id": "synthetic", "risk": 65, "decision": "sample"}}
	hit := sample{"decoy.hit", map[string]any{"node_id": "synthetic", "decoy_id": "demo", "generation": 1}}
	newGeneration := sample{"decoy.hit", map[string]any{"node_id": "synthetic", "decoy_id": "demo", "generation": 2}}
	for i, datum := range []struct {
		second int64
		input  sample
	}{
		{3000, high}, {3009, high}, {3010, high}, {3059, high}, {3060, high}, {3060, medium}, {3060, otherSensor},
		{3060, agent}, {3061, agent}, {3062, distinctScore}, {3060, hit}, {3060, hit}, {3060, newGeneration},
	} {
		err := db.Write(ctx, func(tx *sql.Tx) error {
			return enqueueNotificationTx(ctx, tx, string(rune('a'+i)), datum.input.kind, datum.input.detail, time.Unix(datum.second, 0), 100)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for query, want := range map[string]int{
		"SELECT count(*) FROM notification_events":                                                    13,
		"SELECT count(*) FROM notification_deliveries WHERE connector_id='one'":                       8,
		"SELECT count(*) FROM notification_deliveries WHERE connector_id='two'":                       6,
		"SELECT count(*) FROM notification_groups WHERE event_count=2":                                3,
		"SELECT count(*) FROM notification_deliveries WHERE connector_id='one' AND next_attempt=3060": 1,
		"SELECT total FROM notification_counters WHERE name='route:one:muted'":                        2,
		"SELECT total FROM notification_counters WHERE name='route:one:aggregated'":                   3,
		"SELECT total FROM notification_counters WHERE name='route:two:below_threshold'":              1,
		"SELECT total FROM notification_counters WHERE name='route:two:filtered_kind'":                6,
	} {
		var got int
		if err := db.DB.QueryRow(query).Scan(&got); err != nil || got != want {
			t.Fatalf("%s got %d want %d err=%v", query, got, want, err)
		}
	}
}
