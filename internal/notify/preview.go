package notify

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Coff0xc/sahara/internal/store"
)

var errPayload = errors.New("invalid notification envelope")

// The operator cannot supply free text, message bodies, or destinations to a
// preview. Simulate two identical arrivals at the same instant for each case.
type Preview struct {
	AsOf      int64    `json:"as_of"`
	Synthetic bool     `json:"synthetic"`
	Samples   []Sample `json:"samples"`
}

type Sample struct {
	Kind    string          `json:"kind"`
	Level   string          `json:"level,omitempty"`
	Risk    int             `json:"risk,omitempty"`
	Outcome string          `json:"outcome"`
	Queued  int             `json:"queued"`
	Body    json.RawMessage `json:"example,omitempty"`
}

func PreviewPolicy(policy store.NotificationPolicy, now time.Time) (Preview, error) {
	if err := policy.ValidateSubmission(now); err != nil {
		return Preview{}, err
	}
	out := Preview{AsOf: now.Unix(), Synthetic: true}
	for i, s := range []Sample{
		{Kind: "alert.raised", Level: "medium"}, {Kind: "alert.raised", Level: "high"},
		{Kind: "agent.assessment", Risk: 35}, {Kind: "agent.assessment", Risk: 70}, {Kind: "agent.assessment", Risk: 100},
		{Kind: "decoy.hit"},
	} {
		detail := map[string]any{"severity": s.Level, "sensor_id": "sample", "node_id": "sample", "risk": s.Risk, "decision": "sample", "decoy_id": "sample", "generation": 1}
		s.Outcome = policy.Filter(s.Kind, detail, now)
		if s.Outcome == "" {
			key, seconds := policy.Group(s.Kind, detail)
			count, window := 1, int64(0)
			s.Outcome, s.Queued = "individual", 2
			if key != "" {
				count, window = 2, now.Unix()/seconds
				s.Outcome, s.Queued = "aggregated", 1
			}
			event := fmt.Sprintf("sample-%d", i+1)
			raw, err := json.Marshal(map[string]any{"id": event, "type": s.Kind, "data": detail, "created": now.Unix()})
			if err != nil {
				return Preview{}, err
			}
			var link HandoffLink
			if isHandoff(&policy) {
				link = makeHandoffLink([]byte("synthetic preview"), policy.Template, handoffID(policy.Template)+":"+event, event, "")
			}
			s.Body, err = renderPayload(&policy, string(raw), count, window, link)
			if err != nil {
				return Preview{}, err
			}
		}
		out.Samples = append(out.Samples, s)
	}
	return out, nil
}

func reference(id string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(id)))[:16]
}

func renderPayload(policy *store.NotificationPolicy, payload string, count int, window int64, link HandoffLink) ([]byte, error) {
	if policy == nil {
		return aggregatePayload(payload, count, window, store.NotificationGroupWindowSeconds)
	}
	var source struct {
		ID      string  `json:"id"`
		Kind    string  `json:"type"`
		Created float64 `json:"created"`
		Data    struct {
			Level            string `json:"severity"`
			Risk             int    `json:"risk"`
			OriginalID       string `json:"original_event_id"`
			OriginalDelivery string `json:"original_delivery_id"`
		} `json:"data"`
	}
	if json.Unmarshal([]byte(payload), &source) != nil || source.ID == "" || count < 1 || (count > 1 && policy.WindowSeconds == 0) {
		return nil, errPayload
	}
	detail := map[string]any{}
	title, ref := "", reference(source.ID)
	switch source.Kind {
	case "alert.raised":
		if source.Data.Level != "medium" && source.Data.Level != "high" {
			return nil, errPayload
		}
		detail["severity"] = source.Data.Level
		title = "告警 · " + source.Data.Level
	case "agent.assessment":
		if source.Data.Risk < 35 || source.Data.Risk > 100 {
			return nil, errPayload
		}
		detail["risk"] = source.Data.Risk
		title = fmt.Sprintf("Agent 评估 · 风险 %d/100", source.Data.Risk)
	case "decoy.hit":
		title = "蜜标命中"
	case "event.retracted":
		if source.Data.OriginalID == "" || source.Data.OriginalDelivery == "" {
			return nil, errPayload
		}
		detail["original_event_id"] = source.Data.OriginalID
		detail["original_delivery_id"] = source.Data.OriginalDelivery
		ref = reference(source.Data.OriginalID)
		title = "撤回通知 · 请忽略此前同编号消息"
	default:
		return nil, errPayload
	}
	if isHandoff(policy) {
		if link.Channel != policy.Template || (source.Kind == "event.retracted") != (link.Supersedes != "") || source.Created < 1 || source.Created > 253402300799 {
			return nil, errPayload
		}
		notice := handoffNotice{Schema: handoffSchema, HandoffLink: link, Operation: "report", EventType: source.Kind, Created: int64(source.Created), Count: count, Window: policy.WindowSeconds}
		switch source.Kind {
		case "alert.raised":
			notice.Severity = source.Data.Level
		case "agent.assessment":
			notice.Risk = source.Data.Risk
		case "event.retracted":
			notice.Operation = "correction"
			notice.Window = 0
		}
		return json.Marshal(notice)
	}
	if policy.Template == "slack" || policy.Template == "teams_card" || policy.Template == "email" || isWeCom(policy) {
		text := fmt.Sprintf("Sahara · %s · %s UTC · 编号 %s", title, time.Unix(int64(source.Created), 0).UTC().Format("2006-01-02 15:04:05"), ref)
		if count > 1 {
			text += fmt.Sprintf(" · %d 秒内 %d 条", policy.WindowSeconds, count)
		}
		if isWeCom(policy) {
			return wecomText(text)
		}
		if policy.Template == "slack" {
			return json.Marshal(map[string]string{"text": text})
		}
		if policy.Template == "email" {
			return json.Marshal(mailContent{Subject: mailSubject, Text: text})
		}
		// This is an Adaptive Card payload to an approved signed HTTPS receiver.
		// The receiver owns authentication to its tenant and any later posting.
		card := map[string]any{"$schema": "http://adaptivecards.io/schemas/adaptive-card.json", "type": "AdaptiveCard", "version": "1.2",
			"body": []any{map[string]any{"type": "TextBlock", "text": text, "wrap": true}}}
		attachment := map[string]any{"contentType": "application/vnd.microsoft.card.adaptive", "contentUrl": nil, "content": card}
		return json.Marshal(map[string]any{"type": "message", "attachments": []any{attachment}})
	}
	body, err := json.Marshal(map[string]any{"schema_version": 2, "id": source.ID, "type": source.Kind, "created": source.Created, "data": detail})
	if err != nil {
		return nil, err
	}
	return aggregatePayload(string(body), count, window, policy.WindowSeconds)
}
