package enterprise

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

var ErrCalendarFrozen = errors.New("calendar journal is frozen, review required")

const calendarPackageLimit = 4 << 20

func calendarDigest(s string) bool {
	_, err := hex.DecodeString(s)
	return err == nil && len(s) == 64 && strings.ToLower(s) == s
}

func calendarPath(dir string, n int) string {
	return filepath.Join(dir, fmt.Sprintf("sahara-calendar-%06d.json", n))
}

func calendarDirectory(dir string) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || strings.HasPrefix(filepath.ToSlash(dir), "//") {
		return ErrCalendar
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil || (resolved != dir && (runtime.GOOS != "windows" || !strings.EqualFold(resolved, dir))) || privatefile.CheckDirectory(dir) != nil {
		return ErrCalendar
	}
	return nil
}

func calendarPrefix(prior, next CalendarPackage) bool {
	if prior.SHA256 == "" {
		return next.Spec.Generation == 1 && next.Spec.ParentSHA256 == ""
	}
	if prior.Binding != next.Binding || prior.SHA256 != next.Spec.ParentSHA256 || next.Spec.Generation != prior.Spec.Generation+1 ||
		next.End.Before(prior.End) || len(next.History) < len(prior.History) || len(next.Spec.Facts) < len(prior.Spec.Facts) {
		return false
	}
	// A new package may extend the horizon or append reviewed corrections.
	// Its already-published events, dates and frozen inputs cannot be rewritten.
	a, b := prior.Spec, next.Spec
	a.Through, a.Generation, a.ParentSHA256, a.Approval = b.Through, b.Generation, b.ParentSHA256, b.Approval
	if !slices.Equal(a.Facts, b.Facts[:len(a.Facts)]) {
		return false
	}
	a.Facts = b.Facts
	if digest(a) != digest(b) || digest(prior.Objects) != digest(next.Objects) {
		return false
	}
	for i, r := range prior.History {
		if r.SHA256 != next.History[i].SHA256 {
			return false
		}
	}
	return next.End.After(prior.End) || len(next.History) > len(prior.History)
}

// Reading a journal verifies the stored bytes and chain without rerunning the
// schedule compiler or consulting the current time or installed zone rules.
func readCalendar(path string) (CalendarPackage, error) {
	info, err := privatefile.StatRegular(path)
	if err != nil || info.Size() < 1 || info.Size() > calendarPackageLimit {
		return CalendarPackage{}, ErrCalendarFrozen
	}
	file, err := os.Open(path)
	if err != nil {
		return CalendarPackage{}, ErrCalendarFrozen
	}
	defer file.Close()
	actual, err := file.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return CalendarPackage{}, ErrCalendarFrozen
	}
	data, err := io.ReadAll(io.LimitReader(file, calendarPackageLimit+1))
	var p CalendarPackage
	if err != nil || int64(len(data)) != info.Size() || json.Unmarshal(data, &p) != nil {
		return CalendarPackage{}, ErrCalendarFrozen
	}
	if p.Binding != p.Spec.Binding || p.Spec.Source != "synthetic" || p.Spec.Format != CalendarFormat ||
		len(p.Days) == 0 || len(p.Objects) != 2 || len(p.History) == 0 || !calendarDigest(p.SHA256) {
		return CalendarPackage{}, ErrCalendarFrozen
	}
	// Check canonical encodability before passing disk timestamps to the
	// internal digest helper, which assumes valid JSON values.
	if _, err := json.Marshal(p); err != nil {
		return CalendarPackage{}, ErrCalendarFrozen
	}
	if err := p.seal(); err != nil {
		return CalendarPackage{}, ErrCalendarFrozen
	}
	canonical, err := json.Marshal(p)
	if err != nil || !bytes.Equal(data, canonical) {
		return CalendarPackage{}, ErrCalendarFrozen
	}
	for _, obj := range p.Objects {
		if obj.Inventory.Validate(p.Binding.Site) != nil || obj.Inventory.WorkflowState() == nil || obj.Input.Template != obj.Template ||
			obj.Input.Site != p.Binding.Site || obj.Input.Region != p.Binding.Region {
			return CalendarPackage{}, ErrCalendarFrozen
		}
	}
	return p, nil
}

// A corrupt or skipped generation freezes publication. The caller may still
// display the last verified generation together with the explicit warning.
func LoadCalendar(dir string, b Binding) (CalendarPackage, error) {
	var current CalendarPackage
	if parsed, err := ParseBinding(b.Key()); err != nil || parsed != b {
		return current, ErrScope
	}
	if err := calendarDirectory(dir); err != nil {
		return current, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return current, err
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "sahara-calendar-") {
			continue
		}
		path := calendarPath(dir, current.Spec.Generation+1)
		if entry.Name() != filepath.Base(path) || current.Spec.Generation >= 64 {
			return current, ErrCalendarFrozen
		}
		next, err := readCalendar(path)
		if err != nil || !calendarPrefix(current, next) {
			return current, ErrCalendarFrozen
		}
		if next.Binding != b {
			return CalendarPackage{}, ErrScope
		}
		current = next
	}
	if current.SHA256 == "" {
		return current, os.ErrNotExist
	}
	return current, nil
}

func PublishCalendar(dir string, b Binding, spec CalendarSpec, approvedSHA256 string) (CalendarPackage, error) {
	if !calendarDigest(approvedSHA256) {
		return CalendarPackage{}, ErrCalendar
	}
	p, err := CompileCalendar(b, spec)
	if err != nil {
		return CalendarPackage{}, err
	}
	if p.SHA256 != approvedSHA256 {
		return CalendarPackage{}, ErrCalendar
	}
	current, err := LoadCalendar(dir, b)
	if err != nil && err != os.ErrNotExist {
		return current, err
	}
	if current.SHA256 == p.SHA256 {
		return current, nil
	}
	if !calendarPrefix(current, p) {
		return current, ErrRevision
	}
	data, err := json.Marshal(p)
	if err != nil || len(data) > calendarPackageLimit {
		return current, ErrCalendar
	}
	stage := filepath.Join(dir, ".calendar-"+rand.Text())
	if err := privatefile.WriteExclusive(stage, data); err != nil {
		return current, err
	}
	defer os.Remove(stage)
	// The final name is per generation. An exclusive hard-link publish is the
	// compare-and-set, including between independent processes on the same site.
	if err := privatefile.Publish(stage, calendarPath(dir, spec.Generation)); err != nil {
		if errors.Is(err, os.ErrExist) {
			latest, readErr := LoadCalendar(dir, b)
			if readErr != nil {
				return latest, readErr
			}
			if latest.SHA256 == p.SHA256 {
				return latest, nil
			}
			return latest, ErrRevision
		}
		return current, err
	}
	return p, nil
}
