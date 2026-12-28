package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/Coff0xc/sahara/internal/notify"
	"github.com/Coff0xc/sahara/internal/store"
)

// Offline by design. No site, environment, recipient or proof material is read.
func runNotificationPreview(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 1 && args[0] == "--sample" {
		return json.NewEncoder(stdout).Encode(store.NotificationPolicy{Template: "webhook", Kinds: []string{"alert.raised", "agent.assessment", "decoy.hit"}, MinimumSeverity: "high", MinimumAgentRisk: 70, WindowSeconds: 60})
	}
	if len(args) > 0 {
		fmt.Fprintln(stderr, "usage: sahara notification-preview [--sample] < policy.json")
		if len(args) == 1 && (args[0] == "-h" || args[0] == "--help") {
			return nil
		}
		return errors.New("unexpected argument for notification-preview")
	}
	raw, err := io.ReadAll(io.LimitReader(stdin, 4097))
	if err != nil || len(raw) > 4096 {
		return store.ErrNotificationPolicy
	}
	var p store.NotificationPolicy
	if json.Unmarshal(raw, &p) != nil {
		return store.ErrNotificationPolicy
	}
	preview, err := notify.PreviewPolicy(p, time.Now())
	if err != nil {
		return err
	}
	return json.NewEncoder(stdout).Encode(preview)
}
