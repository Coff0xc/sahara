package main

import (
	"encoding/json"
	"errors"
	"io"

	"github.com/Coff0xc/sahara/internal/enterprise"
)

// Only an explicit publish command with the previously reviewed digest can
// persist a synthetic revision. Directory paths never come from JSON.
func runCalendar(args []string, in io.Reader, out io.Writer) int {
	if len(args) < 2 {
		return 2
	}
	b, err := enterprise.ParseBinding(args[1])
	if err != nil {
		return 2
	}
	var p enterprise.CalendarPackage
	action := args[0]
	enc := json.NewEncoder(out)
	switch {
	case action == "sample" && len(args) == 2:
		sample := enterprise.SyntheticCalendar(b)
		if _, err := enterprise.CompileCalendar(b, sample); err != nil || enc.Encode(sample) != nil {
			return 2
		}
		return 0
	case action == "preview" && len(args) == 2, action == "publish" && len(args) == 4:
		var spec enterprise.CalendarSpec
		if enterprise.Decode(in, &spec) != nil {
			return 2
		}
		if action == "preview" {
			p, err = enterprise.CompileCalendar(b, spec)
		} else {
			p, err = enterprise.PublishCalendar(args[2], b, spec, args[3])
		}
	case action == "show" && len(args) == 3:
		p, err = enterprise.LoadCalendar(args[2], b)
	default:
		return 2
	}
	frozen := errors.Is(err, enterprise.ErrCalendarFrozen)
	if err != nil && (!frozen || p.SHA256 == "") {
		return 2
	}
	if enc.Encode(map[string]any{"format": "sahara-calendar-report-v1", "field_authorized": false, "action": action, "frozen": frozen, "package": p}) != nil {
		return 2
	}
	if frozen {
		return 1
	}
	return 0
}
