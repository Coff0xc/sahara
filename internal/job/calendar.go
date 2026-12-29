package job

import (
	"fmt"
	"slices"
	"time"
)

const maxClosedDates = 64

var weekdayNames = [...]string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

// The first business day anchors the frozen history. Later dates are local
// calendar dates, independent of UTC offsets and the time of day of a request.
func (input *EnterpriseInput) normalizeClosedDates(start, end time.Time) error {
	if len(input.ClosedDates) == 0 {
		input.ClosedDates = nil // Keep older wire formats and digests unchanged.
		return nil
	}
	slices.Sort(input.ClosedDates) // CompileEnterprise owns a private copy.
	for i, label := range input.ClosedDates {
		day, err := time.ParseInLocation(time.DateOnly, label, start.Location())
		if err != nil || day.Format(time.DateOnly) != label {
			return fmt.Errorf("closed_dates[%d] must be a local YYYY-MM-DD", i)
		}
		if !day.After(start) || !day.Before(end) {
			return fmt.Errorf("closed_dates[%d] must follow the open start day and precede the calendar end", i)
		}
		if i > 0 && input.ClosedDates[i-1] == label {
			return fmt.Errorf("closed_dates[%d] repeats a closure", i)
		}
	}
	return nil
}

func (input *EnterpriseInput) scheduled(day time.Time) bool {
	return slices.Contains(input.BusinessDays, weekdayNames[day.Weekday()])
}

func (input *EnterpriseInput) workday(day time.Time) bool {
	if !input.scheduled(day) {
		return false
	}
	if len(input.ClosedDates) == 0 {
		return true
	}
	_, closed := slices.BinarySearch(input.ClosedDates, day.Format(time.DateOnly))
	return !closed
}

// Count dates in [first, first+offset). Full weeks count scheduled weekdays
// only, so subtract only closures that would otherwise have been open.
func (input *EnterpriseInput) workdaysSince(first time.Time, offset int) int {
	whole := offset / 7 * 7
	count := offset / 7 * len(input.BusinessDays)
	if whole > 0 && len(input.ClosedDates) > 0 {
		lo, _ := slices.BinarySearch(input.ClosedDates, first.Format(time.DateOnly))
		hi, _ := slices.BinarySearch(input.ClosedDates, first.AddDate(0, 0, whole).Format(time.DateOnly))
		for _, label := range input.ClosedDates[lo:hi] {
			date, _ := time.Parse(time.DateOnly, label) // Validated, only the weekday matters.
			if input.scheduled(date) {
				count--
			}
		}
	}
	for i := whole; i < offset; i++ {
		if input.workday(first.AddDate(0, 0, i)) {
			count++
		}
	}
	return count
}
