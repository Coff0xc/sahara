package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/notify"
)

func TestNotificationPreviewCLI(t *testing.T) {
	var sample, body, stderr bytes.Buffer
	if err := Run(t.Context(), []string{"notification-preview", "--sample"}, &sample, &stderr); err != nil {
		t.Fatal(err)
	}
	policy := sample.String()
	if err := runNotificationPreview(nil, &sample, &body, &stderr); err != nil {
		t.Fatal(err)
	}
	var preview notify.Preview
	if err := json.Unmarshal(body.Bytes(), &preview); err != nil || !preview.Synthetic || len(preview.Samples) != 6 || preview.Samples[1].Outcome != "aggregated" || stderr.Len() != 0 {
		t.Fatal("preview", err, body.String(), stderr.String())
	}
	for _, template := range []string{"slack", "wecom", "teams_card", "email", "ticket", "soar"} {
		body.Reset()
		changed := strings.Replace(policy, `"webhook"`, `"`+template+`"`, 1)
		var compared notify.Preview
		if err := runNotificationPreview(nil, strings.NewReader(changed), &body, &stderr); err != nil ||
			json.Unmarshal(body.Bytes(), &compared) != nil || !compared.Synthetic || len(compared.Samples) != 6 ||
			compared.Samples[1].Outcome != "aggregated" || stderr.Len() != 0 {
			t.Fatal("local synthetic preview failed", template)
		}
	}
	now := time.Now().Unix()
	for _, invalid := range []string{
		"null", strings.Repeat(" ", 4097) + policy, policy + policy,
		strings.Replace(policy, "{", `{"url":"sample-private",`, 1),
		strings.Replace(policy, "{", `{"template":"slack",`, 1),
		strings.Replace(policy, "{", `{"Template":"slack",`, 1),
		strings.Replace(policy, `"template"`, `"Template"`, 1),
		strings.Replace(policy, `"window_seconds":60`, `"window_seconds":null`, 1),
		strings.Replace(policy, "{", `{"mute_from":null,`, 1),
		strings.Replace(policy, "{", fmt.Sprintf(`{"mute_from":%d,"mute_until":%d,`, now-120, now-60), 1),
	} {
		body.Reset()
		if err := runNotificationPreview(nil, strings.NewReader(invalid), &body, &stderr); err == nil || body.Len() != 0 || strings.Contains(err.Error()+stderr.String(), "sample-private") {
			t.Fatal("accepted invalid input or echoed private value")
		}
	}
}
